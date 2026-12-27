// Read-only synthetic OpenEVSE fixture; no real charger connection.
package main

import (
	"encoding/json"
	"github.com/gorilla/websocket"
	"log"
	"net/http"
	"time"
)

const full = `{"amp":10000,"voltage":230,"power":2300,"pilot":16,"elapsed":120,"session_energy":500,"total_energy":123.5,"state":3,"status":"active","vehicle":1,"manual_override":0}`
const delta = `{"amp":16000,"power":3680}`

func main() {
	up := websocket.Upgrader{}
	h := http.NewServeMux()
	auth := func(w http.ResponseWriter, r *http.Request) bool {
		user, pass, ok := r.BasicAuth()
		if r.Method != http.MethodGet || !ok || user != "lab-fixture" || pass != "synthetic-fixture-only" {
			w.WriteHeader(http.StatusUnauthorized)
			return false
		}
		return true
	}
	h.HandleFunc("/config", func(w http.ResponseWriter, r *http.Request) {
		if !auth(w, r) {
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{"version": "4.1.9", "wifi_serial": "synthetic-lab-evse-001"})
	})
	h.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
		if !auth(w, r) {
			return
		}
		c, e := up.Upgrade(w, r, nil)
		if e != nil {
			return
		}
		defer c.Close()
		c.SetReadLimit(256)
		if c.WriteMessage(websocket.TextMessage, []byte(full)) != nil {
			return
		}
		time.Sleep(1500 * time.Millisecond)
		if c.WriteMessage(websocket.TextMessage, []byte(delta)) != nil {
			return
		}
		for {
			c.SetReadDeadline(time.Now().Add(40 * time.Second))
			_, b, e := c.ReadMessage()
			if e != nil {
				return
			}
			if string(b) != `{"ping":1}` {
				return
			}
			if c.WriteMessage(websocket.TextMessage, []byte(`{"pong":1}`)) != nil {
				return
			}
		}
	})
	log.Fatal(http.ListenAndServe("0.0.0.0:8080", h))
}
