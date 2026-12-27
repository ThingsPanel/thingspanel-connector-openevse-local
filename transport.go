package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

type endpointConfig struct {
	transport, host, addr, user, password string
	port                                  int
	timeout, interval                     time.Duration
}

func numeric(m map[string]any, k string, def, min, max int) (int, error) {
	raw, ok := m[k]
	if !ok || raw == nil || raw == "" {
		return def, nil
	}
	var n int
	switch x := raw.(type) {
	case float64:
		n = int(x)
		if float64(n) != x {
			return 0, fmt.Errorf("%s must be integer", k)
		}
	case int:
		n = x
	case string:
		var err error
		n, err = strconv.Atoi(x)
		if err != nil {
			return 0, fmt.Errorf("%s must be integer", k)
		}
	default:
		return 0, fmt.Errorf("%s must be integer", k)
	}
	if n < min || n > max {
		return 0, fmt.Errorf("%s outside range", k)
	}
	return n, nil
}
func parseConfig(v map[string]any) (endpointConfig, error) {
	rawHost, _ := v["host"].(string)
	if strings.ContainsAny(rawHost, "\r\n\t\x00") {
		return endpointConfig{}, errors.New("invalid host")
	}
	c := endpointConfig{transport: strings.ToLower(value(v, "transport")), host: strings.ToLower(strings.Trim(value(v, "host"), "[]"))}
	if c.transport == "" {
		c.transport = "ws"
	}
	switch c.transport {
	case "ws", "wss":
	default:
		return c, errors.New("transport must be ws or wss")
	}
	if c.host == "" || strings.ContainsAny(c.host, "/\\@?#% \r\n\t") || (strings.Contains(c.host, ":") && net.ParseIP(c.host) == nil) {
		return c, errors.New("host must be hostname or IP, without URL/port")
	}
	def := 80
	if c.transport == "ws" {
		def = 80
	}
	if c.transport == "wss" {
		def = 443
	}
	var e error
	c.port, e = numeric(v, "port", def, 1, 65535)
	if e != nil {
		return c, e
	}
	t, e := numeric(v, "timeout_seconds", 75, 5, 120)
	if e != nil {
		return c, e
	}
	i, e := numeric(v, "interval_seconds", 10, 1, 3600)
	if e != nil {
		return c, e
	}
	c.timeout = time.Duration(t) * time.Second
	c.interval = time.Duration(i) * time.Second
	c.addr = net.JoinHostPort(c.host, strconv.Itoa(c.port))
	c.user, _ = v["user"].(string)
	c.password, _ = v["password"].(string)
	if (c.user == "") != (c.password == "") || len(c.user) > 256 || len(c.password) > 1024 || strings.ContainsAny(c.user, ":\r\n\x00") || strings.ContainsAny(c.password, "\r\n\x00") {
		return c, errors.New("invalid Basic credential pair")
	}
	return c, nil
}
func parseCIDRs(raw string, managed bool) ([]*net.IPNet, error) {
	if strings.TrimSpace(raw) == "" {
		if managed {
			return nil, errors.New("OPENEVSE_ALLOWED_CIDRS required in managed mode")
		}
		raw = "127.0.0.0/8,::1/128"
	}
	var out []*net.IPNet
	for _, item := range strings.Split(raw, ",") {
		_, n, e := net.ParseCIDR(strings.TrimSpace(item))
		if e != nil {
			return nil, errors.New("invalid OPENEVSE_ALLOWED_CIDRS")
		}
		ones, _ := n.Mask.Size()
		if ones == 0 {
			return nil, errors.New("allowlist /0 forbidden")
		}
		out = append(out, n)
	}
	return out, nil
}
func permitted(ip net.IP, allow []*net.IPNet) bool {
	if ip == nil || ip.IsUnspecified() || ip.IsMulticast() || ip.IsLinkLocalUnicast() {
		return false
	}
	for _, n := range allow {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}
func dialAllowed(ctx context.Context, network, address string, allow []*net.IPNet) (net.Conn, error) {
	host, port, e := net.SplitHostPort(address)
	if e != nil {
		return nil, errors.New("invalid upstream address")
	}
	ips, e := net.DefaultResolver.LookupIPAddr(ctx, host)
	if e != nil || len(ips) == 0 {
		return nil, errors.New("upstream DNS failed")
	}
	// Reject mixed DNS response rather than choosing a possibly unsafe endpoint.
	for _, ip := range ips {
		if !permitted(ip.IP, allow) {
			return nil, errors.New("upstream address outside operator allowlist")
		}
	}
	d := net.Dialer{}
	var last error
	for _, ip := range ips {
		conn, e := d.DialContext(ctx, network, net.JoinHostPort(ip.IP.String(), port))
		if e == nil {
			return conn, nil
		}
		last = e
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	_ = last
	return nil, errors.New("upstream connection failed")
}

const maxFrame = 128 * 1024

type sample struct {
	remoteID string
	values   map[string]any
	observed time.Time
}

func (c endpointConfig) auth() http.Header {
	h := http.Header{}
	if c.user != "" {
		h.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(c.user+":"+c.password)))
	}
	return h
}

var stableVersion = regexp.MustCompile(`^[vV]?(\d+)\.(\d+)\.(\d+)$`)

func supportedVersion(v string) bool {
	parts := stableVersion.FindStringSubmatch(v)
	if parts == nil {
		return false
	}
	ver := [3]int{}
	for i := range ver {
		n, err := strconv.Atoi(parts[i+1])
		if err != nil {
			return false
		}
		ver[i] = n
	}
	min := [3]int{4, 1, 9}
	for i, n := range ver {
		if n != min[i] {
			return n > min[i]
		}
	}
	return true
}
func identity(ctx context.Context, c endpointConfig, allow []*net.IPNet) (string, error) {
	dial := func(ctx context.Context, n, a string) (net.Conn, error) { return dialAllowed(ctx, n, a, allow) }
	tr := &http.Transport{DialContext: dial, DisableKeepAlives: true, TLSHandshakeTimeout: 10 * time.Second}
	defer tr.CloseIdleConnections()
	client := http.Client{Transport: tr, Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	scheme := "http"
	if c.transport == "wss" {
		scheme = "https"
	}
	endpoint := url.URL{Scheme: scheme, Host: c.addr, Path: "/config"}
	req, e := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if e != nil {
		return "", errors.New("invalid upstream config request")
	}
	req.Header = c.auth()
	resp, e := client.Do(req)
	if e != nil {
		return "", errors.New("upstream config request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", errors.New("upstream config rejected")
	}
	raw, e := io.ReadAll(io.LimitReader(resp.Body, maxFrame+1))
	if e != nil || len(raw) > maxFrame {
		return "", errors.New("upstream config too large")
	}
	var cfg struct {
		Version string `json:"version"`
		Serial  string `json:"wifi_serial"`
	}
	if json.Unmarshal(raw, &cfg) != nil || !supportedVersion(cfg.Version) {
		return "", errors.New("unsupported WiFi firmware (require stable >= 4.1.9)")
	}
	serial := strings.TrimSpace(cfg.Serial)
	if serial == "" || len(serial) > 256 || strings.ContainsAny(serial, "\r\n\x00") {
		return "", errors.New("missing stable WiFi serial")
	}
	sum := sha256.Sum256([]byte("openevse\x00" + serial))
	return "evse-" + hex.EncodeToString(sum[:16]), nil
}

type field struct {
	src, dst             string
	scale                float64
	nonnegative, integer bool
}

// Names and units are from official OpenEVSE status contract. No RFID, claims or control.
var numericFields = []field{
	{"amp", "current_a", 0.001, true, false}, {"voltage", "voltage_v", 1, true, false},
	{"power", "power_w", 1, true, false}, {"pilot", "pilot_a", 1, true, false},
	{"elapsed", "elapsed_s", 1, true, false}, {"session_energy", "session_energy_kwh", 0.001, true, false},
	{"total_energy", "total_energy_kwh", 1, true, false}, {"state", "state", 1, true, true},
	{"vehicle", "vehicle_connected", 1, true, true}, {"manual_override", "manual_override", 1, true, true},
}

func mergeFrame(prev map[string]any, b []byte) (map[string]any, bool, error) {
	var raw map[string]json.RawMessage
	if len(b) > maxFrame || json.Unmarshal(b, &raw) != nil || raw == nil {
		return nil, false, errors.New("invalid status frame")
	}
	next := clone(prev)
	if next == nil {
		next = map[string]any{}
	}
	changed := false
	for _, f := range numericFields {
		v, ok := raw[f.src]
		if !ok {
			continue
		}
		if string(v) == "null" {
			if f.src == "state" || f.src == "vehicle" {
				return nil, false, errors.New("mandatory state field missing")
			}
			delete(next, f.dst)
			changed = true
			continue
		}
		var n float64
		if json.Unmarshal(v, &n) != nil || math.IsNaN(n) || math.IsInf(n, 0) || (f.nonnegative && n < 0) || (f.integer && math.Trunc(n) != n) {
			return nil, false, errors.New("invalid status field")
		}
		if f.src == "state" && !((n >= 1 && n <= 11) || n == 254 || n == 255) {
			return nil, false, errors.New("unknown controller state")
		}
		if (f.src == "vehicle" || f.src == "manual_override") && n != 0 && n != 1 {
			return nil, false, errors.New("invalid status flag")
		}
		next[f.dst] = n * f.scale
		changed = true
	}
	if v, ok := raw["status"]; ok {
		if string(v) == "null" {
			delete(next, "charger_status")
			changed = true
		} else {
			var s string
			if json.Unmarshal(v, &s) != nil {
				return nil, false, errors.New("invalid charger status")
			}
			switch s {
			case "active", "disabled", "none", "unknown":
				next["charger_status"] = s
			default:
				return nil, false, errors.New("unknown charger status")
			}
			changed = true
		}
	}
	return next, changed, nil
}
func openStatus(ctx context.Context, c endpointConfig, allow []*net.IPNet) (*websocket.Conn, string, error) {
	remote, e := identity(ctx, c, allow)
	if e != nil {
		return nil, "", e
	}
	d := websocket.Dialer{HandshakeTimeout: 10 * time.Second, NetDialContext: func(ctx context.Context, n, a string) (net.Conn, error) { return dialAllowed(ctx, n, a, allow) }}
	endpoint := url.URL{Scheme: c.transport, Host: c.addr, Path: "/ws"}
	conn, resp, e := d.DialContext(ctx, endpoint.String(), c.auth())
	if e != nil {
		if resp != nil && resp.Body != nil {
			resp.Body.Close()
		}
		return nil, "", errors.New("upstream WebSocket handshake failed")
	}
	conn.SetReadLimit(maxFrame)
	return conn, remote, nil
}

// readSession starts with a fresh map: no stale values survive disconnect, and
// only accepted status or a ping/pong confirmation can refresh telemetry.
func readSession(ctx context.Context, c endpointConfig, allow []*net.IPNet, expected string, firstOnly bool, emit func(sample) error) error {
	conn, remote, e := openStatus(ctx, c, allow)
	if e != nil {
		return e
	}
	defer conn.Close()
	stopClose := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stopClose()
	if expected != "" && remote != expected {
		return errors.New("upstream WiFi serial changed")
	}
	state := map[string]any{}
	var last time.Time
	pingPeriod := 30 * time.Second
	if c.timeout/2 < pingPeriod {
		pingPeriod = c.timeout / 2
	}
	// The only client message is OpenEVSE's documented read-session keepalive.
	done := make(chan struct{})
	pingCtx, cancel := context.WithCancel(ctx)
	defer func() { cancel(); <-done }()
	go func() {
		defer close(done)
		ticker := time.NewTicker(pingPeriod)
		defer ticker.Stop()
		for {
			select {
			case <-pingCtx.Done():
				return
			case <-ticker.C:
				_ = conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
				if conn.WriteMessage(websocket.TextMessage, []byte(`{"ping":1}`)) != nil {
					_ = conn.Close()
					return
				}
			}
		}
	}()
	ready := false
	firstDeadline := time.Now().Add(c.timeout)
	lastValid := time.Now()
	for {
		deadline := lastValid.Add(c.timeout)
		if !ready {
			deadline = firstDeadline
		}
		if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
			deadline = d
		}
		_ = conn.SetReadDeadline(deadline)
		kind, b, e := conn.ReadMessage()
		if e != nil {
			return errors.New("status stream disconnected or timed out")
		}
		if kind != websocket.TextMessage {
			return errors.New("unexpected upstream status message type")
		}
		next, changed, e := mergeFrame(state, b)
		if e != nil {
			return e
		}
		state = next
		if !ready {
			// The firmware sends a full status document on connect. Do not
			// announce a device before the mandatory status and vehicle keys.
			if _, ok := state["state"]; !ok {
				continue
			}
			if _, ok := state["vehicle_connected"]; !ok {
				continue
			}
			ready = true
		}
		var hb struct {
			Pong int `json:"pong"`
		}
		_ = json.Unmarshal(b, &hb)
		now := time.Now()
		if changed || hb.Pong == 1 {
			lastValid = now
		}
		if last.IsZero() || ((changed || hb.Pong == 1) && now.Sub(last) >= c.interval) {
			if e = emit(sample{remote, clone(state), now.UTC()}); e != nil {
				return e
			}
			last = now
			if firstOnly {
				return nil
			}
		}
	}
}
func collect(ctx context.Context, c endpointConfig, allow []*net.IPNet) (s sample, e error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	e = readSession(ctx, c, allow, "", true, func(x sample) error { s = x; return nil })
	return
}
func stream(ctx context.Context, c endpointConfig, allow []*net.IPNet, remote string, emit func(sample) error) error {
	return readSession(ctx, c, allow, remote, false, emit)
}
