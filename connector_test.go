package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	sdk "github.com/thingspanel/device-connector-sdk-go"
)

const fixtureFull = `{"amp":16000,"voltage":230,"power":3680,"pilot":16,"elapsed":120,"session_energy":500,"total_energy":123.5,"state":3,"status":"active","vehicle":1,"manual_override":0,"rfid_auth":"not-for-telemetry"}`

func allowLoop(t *testing.T) []*net.IPNet {
	t.Helper()
	n, e := parseCIDRs("127.0.0.1/32", true)
	if e != nil {
		t.Fatal(e)
	}
	return n
}

type fakeFirmware struct {
	server       *httptest.Server
	fail         atomic.Bool
	badSerial    atomic.Bool
	sessions     atomic.Int64
	writes       atomic.Int64
	authFailures atomic.Int64
}

func firmware(t *testing.T, user, pass string) *fakeFirmware {
	t.Helper()
	f := &fakeFirmware{}
	up := websocket.Upgrader{}
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			f.writes.Add(1)
			w.WriteHeader(405)
			return
		}
		gotUser, gotPass, _ := r.BasicAuth()
		if gotUser != user || gotPass != pass {
			f.authFailures.Add(1)
			w.WriteHeader(401)
			return
		}
		if f.fail.Load() {
			w.WriteHeader(503)
			return
		}
		switch r.URL.Path {
		case "/config":
			serial := "fixture-wifi-serial"
			if f.badSerial.Load() {
				serial = "different-wifi-serial"
			}
			fmt.Fprintf(w, `{"version":"4.1.9","wifi_serial":%q,"ssid":"not-for-discovery"}`, serial)
		case "/ws":
			c, e := up.Upgrade(w, r, nil)
			if e != nil {
				return
			}
			defer c.Close()
			f.sessions.Add(1)
			if c.WriteMessage(websocket.TextMessage, []byte(fixtureFull)) != nil {
				return
			}
			done := make(chan struct{})
			go func() {
				defer close(done)
				for {
					_, b, e := c.ReadMessage()
					if e != nil {
						return
					}
					if string(b) != `{"ping":1}` {
						f.writes.Add(1)
					}
				}
			}()
			timer := time.NewTicker(100 * time.Millisecond)
			defer timer.Stop()
			start := time.Now()
			sent := false
			for {
				select {
				case <-done:
					return
				case <-timer.C:
					if f.fail.Load() || f.badSerial.Load() {
						return
					}
					if !sent && time.Since(start) >= 1100*time.Millisecond {
						if c.WriteMessage(websocket.TextMessage, []byte(`{"amp":0,"power":0,"state":2}`)) != nil {
							return
						}
						sent = true
					}
				}
			}
		default:
			f.writes.Add(1)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.server.Close)
	return f
}
func settings(t *testing.T, f *fakeFirmware, user, pass string) map[string]any {
	t.Helper()
	u, _ := url.Parse(f.server.URL)
	host, port, e := net.SplitHostPort(u.Host)
	if e != nil {
		t.Fatal(e)
	}
	return map[string]any{"transport": "ws", "host": host, "port": port, "timeout_seconds": 5, "interval_seconds": 1, "user": user, "password": pass}
}
func TestDecodeAndDelta(t *testing.T) {
	s, ok, e := mergeFrame(map[string]any{}, []byte(fixtureFull))
	if e != nil || !ok {
		t.Fatal(e)
	}
	must := map[string]any{"current_a": 16.0, "voltage_v": 230.0, "power_w": 3680.0, "pilot_a": 16.0, "elapsed_s": 120.0, "session_energy_kwh": 0.5, "total_energy_kwh": 123.5, "vehicle_connected": 1.0, "state": 3.0, "manual_override": 0.0, "charger_status": "active"}
	if marshal(s) != marshal(must) {
		t.Fatalf("unexpected normalized data: %v", s)
	}
	d, ok, e := mergeFrame(s, []byte(`{"amp":0,"voltage":null,"state":2}`))
	if e != nil || !ok || d["current_a"] != float64(0) || d["power_w"] != float64(3680) || d["state"] != float64(2) || d["voltage_v"] != nil {
		t.Fatal("delta values mismatch")
	}
	if s["current_a"] != 16.0 || s["voltage_v"] != 230.0 {
		t.Fatal("old snapshot mutated")
	}
	for _, raw := range []string{`{"amp":"zero"}`, `{"state":99}`, `{"vehicle":2}`, `{"power":-1}`, `{"state":null}`, `{"elapsed":1e999}`, `[]`, `null`} {
		if _, _, e := mergeFrame(s, []byte(raw)); e == nil {
			t.Fatalf("malformed accepted: %s", raw)
		}
	}
	for _, version := range []string{"4.1.8", "master_x", "4.1.9-beta", ""} {
		if supportedVersion(version) {
			t.Fatal("unsupported version accepted")
		}
	}
	for _, version := range []string{"4.1.9", "5.0.0", "v4.2.0"} {
		if !supportedVersion(version) {
			t.Fatal("supported version rejected")
		}
	}
}
func TestSDKDiscoveryAndForm(t *testing.T) {
	f := firmware(t, "fixture-user", "fixture-secret")
	h := newHandler(sdk.ConnectorInfo{}, allowLoop(t))
	server := httptest.NewServer(sdk.NewServer(sdk.ConnectorInfo{ServiceIdentifier: "openevse-local", InstanceID: "test"}, h))
	defer server.Close()
	get := func(path string) string {
		r, e := http.Get(server.URL + path)
		if e != nil {
			t.Fatal(e)
		}
		defer r.Body.Close()
		b, e := io.ReadAll(r.Body)
		if e != nil {
			t.Fatal(e)
		}
		return string(b)
	}
	if !strings.Contains(get("/health"), "ok") || !strings.Contains(get("/api/v1/form/config"), "password") || !strings.Contains(get("/api/v1/form/config?form_type=CFG"), "device_number") {
		t.Fatal("SDK health/form")
	}
	cfg := settings(t, f, "fixture-user", "fixture-secret")
	voucher := marshal(cfg)
	ds, e := h.ListDevices(context.Background(), sdk.DeviceListRequest{Voucher: voucher, Page: 1})
	if e != nil || len(ds.List) != 1 {
		t.Fatalf("discovery %v", e)
	}
	dev := ds.List[0]
	var protocol map[string]string
	if json.Unmarshal([]byte(dev.ProtocolConfig), &protocol) != nil || protocol["device_number"] != dev.DeviceNumber || protocol["remote_id"] != dev.DeviceNumber || !strings.HasPrefix(dev.DeviceNumber, "evse-") {
		t.Fatal("stable original external ID missing")
	}
	data := get("/api/v1/plugin/device/list?voucher=" + url.QueryEscape(voucher) + "&page=1")
	if !strings.Contains(data, dev.DeviceNumber) || strings.Contains(data, "fixture-secret") || strings.Contains(data, "fixture-wifi-serial") {
		t.Fatal("discovery missing or leaked credentials")
	}
	if strings.Contains(get("/api/v1/plugin/device/list?voucher="+url.QueryEscape(voucher)+"&page=2"), "device_name") {
		t.Fatal("pagination")
	}
	r, e := http.Post(server.URL+"/api/v1/device/command", "application/json", strings.NewReader(`{"device_id":"test","command":{"enable":true}}`))
	if e != nil {
		t.Fatal(e)
	}
	defer r.Body.Close()
	if r.StatusCode < 300 {
		t.Fatal("write accepted")
	}
	if f.writes.Load() != 0 {
		t.Fatal("non-read upstream request")
	}
}
func TestAccessLimits(t *testing.T) {
	f := firmware(t, "fixture-user", "fixture-secret")
	c, e := parseConfig(settings(t, f, "fixture-user", "wrong"))
	if e != nil {
		t.Fatal(e)
	}
	if _, e := collect(context.Background(), c, allowLoop(t)); e == nil || strings.Contains(e.Error(), "wrong") {
		t.Fatal("auth rejection or leak")
	}
	c, e = parseConfig(settings(t, f, "fixture-user", "fixture-secret"))
	if e != nil {
		t.Fatal(e)
	}
	deny, _ := parseCIDRs("192.0.2.10/32", true)
	if _, e := collect(context.Background(), c, deny); e == nil {
		t.Fatal("allowlist bypass")
	}
	for _, raw := range []string{"", "0.0.0.0/0", "::/0", "bad"} {
		if _, e := parseCIDRs(raw, true); e == nil {
			t.Fatal("invalid allowlist accepted")
		}
	}
	for _, host := range []string{"http://test", "x@y", "a:b", "a%2f", "x\n", "foo/bar"} {
		if _, e := parseConfig(map[string]any{"host": host}); e == nil {
			t.Fatalf("invalid host accepted %q", host)
		}
	}
	// A redirect must not send authentication to the target, even on the same origin.
	var reached atomic.Bool
	dest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { reached.Store(true) }))
	defer dest.Close()
	redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, dest.URL, 302) }))
	defer redir.Close()
	orig := f.server
	f.server = redir
	c, _ = parseConfig(settings(t, f, "fixture-user", "fixture-secret"))
	f.server = orig
	if _, e := identity(context.Background(), c, allowLoop(t)); e == nil || reached.Load() {
		t.Fatal("redirect followed")
	}
}

type wireEvent struct {
	id, token string
	s         *sample
}

func awaitEvent(t *testing.T, events <-chan wireEvent, match func(wireEvent) bool) wireEvent {
	t.Helper()
	timer := time.NewTimer(8 * time.Second)
	defer timer.Stop()
	for {
		select {
		case e := <-events:
			if match(e) {
				return e
			}
		case <-timer.C:
			t.Fatal("missing lifecycle event")
			return wireEvent{}
		}
	}
}
func TestMockPlatformLifecycle(t *testing.T) {
	f := firmware(t, "fixture-user", "fixture-secret")
	cfg := settings(t, f, "fixture-user", "fixture-secret")
	c, e := parseConfig(cfg)
	if e != nil {
		t.Fatal(e)
	}
	s, e := collect(context.Background(), c, allowLoop(t))
	if e != nil {
		t.Fatal(e)
	}
	var mu sync.Mutex
	token := "device-A"
	present := true
	platform := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer runtime-only" || r.URL.Path != "/api/v1/plugin/service/access/list" {
			w.WriteHeader(403)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		devices := []map[string]any{}
		if present {
			devices = append(devices, map[string]any{"id": "bound", "device_number": "svc-namespaced", "protocol_config": map[string]any{"remote_id": s.remoteID, "device_number": s.remoteID, "host": "169.254.169.254", "password": "malicious-device-override"}, "voucher": map[string]any{"username": token}})
		}
		json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{{"voucher": cfg, "devices": devices}}})
	}))
	defer platform.Close()
	info := sdk.ConnectorInfo{ServiceIdentifier: "openevse-local", RuntimeToken: "runtime-only", BackendURL: platform.URL}
	h := newHandler(info, allowLoop(t))
	defer h.clearBindings()
	client := sdk.NewPlatformClient(info, nil)
	events := make(chan wireEvent, 64)
	h.sink = func(id, token string, s *sample) error { events <- wireEvent{id, token, s}; return nil }
	reconcile := func() {
		if e := reconcileOnce(context.Background(), client, h); e != nil {
			t.Fatal(e)
		}
	}
	reconcile()
	bound, _ := h.snapshot()
	if value(bound["bound"], "device_number") != s.remoteID || value(bound["bound"], "platform_device_number") != "svc-namespaced" || value(bound["bound"], "password") != "fixture-secret" {
		t.Fatal("identity or credentials incorrectly merged")
	}
	match := func(x wireEvent) bool { return x.id == "bound" && x.token == "device-A" && x.s != nil }
	awaitEvent(t, events, match)
	x := awaitEvent(t, events, func(x wireEvent) bool { return match(x) && x.s.values["current_a"] == float64(0) })
	if x.s.values["total_energy_kwh"] != 123.5 || x.s.values["voltage_v"] != 230.0 {
		t.Fatal("delta lost full status fields")
	}
	f.fail.Store(true)
	awaitEvent(t, events, func(x wireEvent) bool { return x.id == "bound" && x.s == nil })
	f.fail.Store(false)
	awaitEvent(t, events, func(x wireEvent) bool { return match(x) && x.s.values["current_a"] == 16.0 })
	f.badSerial.Store(true)
	awaitEvent(t, events, func(x wireEvent) bool { return x.id == "bound" && x.s == nil })
	f.badSerial.Store(false)
	mu.Lock()
	token = "device-B"
	mu.Unlock()
	reconcile()
	awaitEvent(t, events, func(x wireEvent) bool { return x.id == "bound" && x.token == "device-B" && x.s != nil })
	mu.Lock()
	present = false
	mu.Unlock()
	reconcile()
	if b, _ := h.snapshot(); len(b) != 0 {
		t.Fatal("binding left after unbind")
	}
	for len(events) > 0 {
		<-events
	}
	select {
	case <-events:
		t.Fatal("telemetry after unbind")
	case <-time.After(250 * time.Millisecond):
	}
	if f.writes.Load() != 0 {
		t.Fatal("control request was sent")
	}
}

func TestIdentityMismatchAndWSSVerification(t *testing.T) {
	f := firmware(t, "fixture-user", "fixture-secret")
	cfg := settings(t, f, "fixture-user", "fixture-secret")
	c, e := parseConfig(cfg)
	if e != nil {
		t.Fatal(e)
	}
	s, e := collect(context.Background(), c, allowLoop(t))
	if e != nil {
		t.Fatal(e)
	}
	f.badSerial.Store(true)
	emitted := false
	e = stream(context.Background(), c, allowLoop(t), s.remoteID, func(s sample) error { emitted = true; return nil })
	if e == nil || emitted {
		t.Fatal("replacement serial accepted")
	}
	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("untrusted HTTPS accepted") }))
	defer tlsSrv.Close()
	u, _ := url.Parse(tlsSrv.URL)
	host, port, e := net.SplitHostPort(u.Host)
	if e != nil {
		t.Fatal(e)
	}
	c, e = parseConfig(map[string]any{"transport": "wss", "host": host, "port": port})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = collect(context.Background(), c, allowLoop(t)); e == nil {
		t.Fatal("untrusted TLS accepted")
	}
}
