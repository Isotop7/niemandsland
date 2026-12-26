package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"niemandsland/internal/ble"
	"niemandsland/internal/blelink"
	"niemandsland/internal/ftms"
)

// This file is the transport for server-side Bluetooth (issue #86): one
// SSE stream of session events and the JSON command endpoints the
// serverble.js client calls. The session itself lives in internal/ble; in
// browser mode every endpoint answers 409 and the page never calls them.

// bleScanFilters maps a device slot to the advertised service a scan
// filters by. The Click slots map to "": their two service UUIDs cannot
// both be expressed in one filter, so they scan unfiltered. An empty slot
// (scan all) is not in the map and skips the known-slot check.
var bleScanFilters = map[string]string{
	"trainer": blelink.UUID16(ftms.ServiceFTMS),
	"hr":      blelink.UUID16(ftms.ServiceHeartRate),
	"csc":     blelink.UUID16(ftms.ServiceCSC),
	"power":   blelink.UUID16(ftms.ServicePower),
	"click":   "",
	"click-2": "",
}

// bleUnavailable answers the endpoints when server mode is off. The probe
// error that put the app into browser mode names D-Bus sockets and paths; it
// stays in the startup log, and every client gets a fixed message.
func (s *Server) bleUnavailable(w http.ResponseWriter) bool {
	if s.ble != nil {
		return false
	}
	message := "Server Bluetooth mode is off; start the app with --ble server."
	if s.bleProbeFailed {
		message = "Server Bluetooth mode is unavailable; the adapter could not be reached."
	}
	writeJSONError(w, http.StatusConflict, message)
	return true
}

// bleErrorResponse answers a failed session call with the session's
// rider-facing text for a PublicError and the fixed fallback otherwise. A
// transport error (BlueZ, D-Bus) goes to the log; a PublicError is already a
// plain sentence the client shows, and one that repeats every control step
// would only flood the log.
func (s *Server) bleErrorResponse(w http.ResponseWriter, op string, err error, fallback string) {
	var pe *ble.PublicError
	if errors.As(err, &pe) {
		writeJSONError(w, http.StatusBadRequest, sentence(pe.Error()))
		return
	}
	s.log.Printf("ble %s: %v", op, err)
	writeJSONError(w, http.StatusBadRequest, fallback)
}

// handleBLEEvents streams the session events as SSE. The snapshot comes
// first so a fresh client starts from the full state; a heartbeat comment
// keeps intermediaries from closing the idle stream.
func (s *Server) handleBLEEvents(w http.ResponseWriter, r *http.Request) {
	if s.bleUnavailable(w) {
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSONError(w, http.StatusInternalServerError, "Streaming is not supported.")
		return
	}
	// The server's WriteTimeout would cut the stream after two minutes; a
	// ride lasts longer. Clear the deadline for this connection.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)

	events, cancel := s.ble.Subscribe()
	defer cancel()

	write := func(e ble.Event) bool {
		data, err := json.Marshal(e.Data)
		if err != nil {
			s.log.Printf("ble event %s: %v", e.Type, err)
			return true
		}
		if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", e.Type, data); err != nil {
			return false
		}
		flusher.Flush()
		return true
	}
	for _, e := range s.ble.Snapshot() {
		if !write(e) {
			return
		}
	}

	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-s.done:
			return
		case <-heartbeat.C:
			if _, err := fmt.Fprintf(w, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
		case e := <-events:
			if !write(e) {
				return
			}
		}
	}
}

// bleScanRequest is the POST /ble/scan body.
type bleScanRequest struct {
	Slot    string `json:"slot"`
	Seconds int    `json:"seconds"`
}

// handleBLEScan runs a scan and answers with the devices seen.
func (s *Server) handleBLEScan(w http.ResponseWriter, r *http.Request) {
	if s.bleUnavailable(w) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	var req bleScanRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "The scan request could not be read.")
		return
	}
	filter, known := bleScanFilters[req.Slot]
	if req.Slot != "" && !known {
		writeJSONError(w, http.StatusBadRequest, "Unknown device slot.")
		return
	}
	seconds := req.Seconds
	if seconds <= 0 {
		seconds = 8
	}
	if seconds > 15 {
		seconds = 15
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Duration(seconds)*time.Second)
	defer cancel()
	devices, err := s.ble.Scan(ctx, filter)
	if err != nil {
		s.log.Printf("ble scan %s: %v", req.Slot, err)
		writeJSONError(w, http.StatusBadGateway, "The scan failed.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"devices": devices})
}

// bleConnectRequest is the POST /ble/connect body.
type bleConnectRequest struct {
	Slot string `json:"slot"`
	ID   string `json:"id"`
}

// handleBLEConnect opens a slot's link to a scanned device.
func (s *Server) handleBLEConnect(w http.ResponseWriter, r *http.Request) {
	if s.bleUnavailable(w) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	var req bleConnectRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "The connect request could not be read.")
		return
	}
	if req.Slot == "" || req.ID == "" {
		writeJSONError(w, http.StatusBadRequest, "The connect request needs a slot and a device id.")
		return
	}
	if err := s.ble.Connect(req.Slot, req.ID); err != nil {
		s.bleErrorResponse(w, "connect "+req.Slot+" "+req.ID, err, "The device could not be connected.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// bleDisconnectRequest is the POST /ble/disconnect body.
type bleDisconnectRequest struct {
	Slot string `json:"slot"`
}

// handleBLEDisconnect closes a slot's link.
func (s *Server) handleBLEDisconnect(w http.ResponseWriter, r *http.Request) {
	if s.bleUnavailable(w) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	var req bleDisconnectRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "The disconnect request could not be read.")
		return
	}
	s.ble.Disconnect(req.Slot)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// bleControlRequest is the POST /ble/control body; the fields match
// ble.ControlArgs plus the operation name.
type bleControlRequest struct {
	Op        string  `json:"op"`
	Watts     float64 `json:"watts"`
	Level     float64 `json:"level"`
	WindSpeed float64 `json:"windSpeed"`
	Grade     float64 `json:"grade"`
	Crr       float64 `json:"crr"`
	Cw        float64 `json:"cw"`
	Cancel    bool    `json:"cancel"`
}

// handleBLEControl runs one control point operation and answers when the
// trainer's indication arrived, like the promise ble.js returns.
func (s *Server) handleBLEControl(w http.ResponseWriter, r *http.Request) {
	if s.bleUnavailable(w) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	var req bleControlRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "The control request could not be read.")
		return
	}
	err := s.ble.Control(req.Op, ble.ControlArgs{
		Watts:     req.Watts,
		Level:     req.Level,
		WindSpeed: req.WindSpeed,
		Grade:     req.Grade,
		Crr:       req.Crr,
		Cw:        req.Cw,
		Cancel:    req.Cancel,
	})
	if err != nil {
		s.bleErrorResponse(w, "control "+req.Op, err, "The trainer did not accept the command.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
