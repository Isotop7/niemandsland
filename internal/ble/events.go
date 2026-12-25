// Package ble is the server-side Bluetooth session for --ble server mode
// (issue #86). It owns the GATT links for the trainer, the heart rate strap,
// the cadence sensor, the power meter and the two Zwift Click slots, and
// ports the connection logic of web/static/js/ble.js to Go: the control
// point write queue with its indication timeout, the reconnect backoff and
// the Click handshake. Protocol bytes come from internal/ftms and
// internal/click; the link itself from internal/blelink.
//
// The browser keeps its own ble.js for Web Bluetooth mode. Both sides emit
// the same event shapes, so the ride engine does not know which link feeds
// it. Tests drive the session through the blelink Fake central.
package ble

import (
	"sync"
	"time"

	"niemandsland/internal/ftms"
)

// Event is one session event. Type names the payload shape; the transport
// (internal/server) marshals Data as JSON and the browser client dispatches
// on Type, mirroring the BLE.on events of ble.js.
type Event struct {
	Type string
	Data any
}

// DeviceEvent is the full slot snapshot. ble.js emits a smaller device
// event and keeps the rest on its slot object; the server sends everything
// the browser mirror needs in one event.
type DeviceEvent struct {
	Kind         string         `json:"kind"`
	State        string         `json:"state"`
	Name         string         `json:"name"`
	Detail       string         `json:"detail"`
	Error        string         `json:"error"`
	Info         map[string]any `json:"info"`
	Features     *ftms.Features `json:"features"`
	Ranges       map[string]any `json:"ranges"`
	ControlPoint bool           `json:"controlPoint"`
	ClickVersion string         `json:"clickVersion,omitempty"`
}

// ControlEvent reports whether the trainer holds the control point.
type ControlEvent struct {
	HasControl bool   `json:"hasControl"`
	Reason     string `json:"reason"`
}

// BikeEvent is one Indoor Bike Data notification.
type BikeEvent struct {
	Data *ftms.IndoorBikeData `json:"data"`
	Raw  string               `json:"raw"`
	At   int64                `json:"at"`
}

// HREvent is one Heart Rate Measurement notification.
type HREvent struct {
	Data *ftms.HeartRateData `json:"data"`
	Raw  string              `json:"raw"`
	At   int64               `json:"at"`
}

// CSCEvent is one CSC Measurement notification with the cadence derived
// from the previous sample.
type CSCEvent struct {
	Data    *ftms.CSCData `json:"data"`
	Cadence *float64      `json:"cadence"`
	At      int64         `json:"at"`
}

// PowerEvent is one Cycling Power Measurement notification.
type PowerEvent struct {
	Data  *ftms.CyclingPowerData `json:"data"`
	Power int                    `json:"power"`
	Raw   string                 `json:"raw"`
	At    int64                  `json:"at"`
}

// ClickEvent is one decoded button press.
type ClickEvent struct {
	Button string `json:"button"`
	Slot   string `json:"slot"`
	At     int64  `json:"at"`
}

// LogEvent is one trace line. Kind names the traffic (control, bike, hr,
// click, ...); ble.js sends only control traffic to its log listeners and
// sends the rest to the debug log, and the browser client keeps that split.
type LogEvent struct {
	Kind string `json:"kind"`
	Dir  string `json:"dir"`
	Hex  string `json:"hex"`
	Text string `json:"text"`
	At   int64  `json:"at"`
}

// nowMs is Date.now() in milliseconds.
func nowMs() int64 {
	return time.Now().UnixMilli()
}

// emitter fans events out to the subscribed channels. Sends never block:
// a slow consumer misses events rather than stalling the session, the same
// tradeoff the capped browser log rings make.
type emitter struct {
	mu        sync.Mutex
	listeners map[chan Event]struct{}
}

func newEmitter() *emitter {
	return &emitter{listeners: map[chan Event]struct{}{}}
}

// subscribe registers a buffered channel and returns it with a cancel
// function. The buffer absorbs bursts; a full channel drops the event.
func (e *emitter) subscribe() (chan Event, func()) {
	ch := make(chan Event, 256)
	e.mu.Lock()
	e.listeners[ch] = struct{}{}
	e.mu.Unlock()
	return ch, func() {
		e.mu.Lock()
		delete(e.listeners, ch)
		e.mu.Unlock()
		close(ch)
	}
}

// emit sends the event to every listener without blocking. The session
// mutex may be held here: sending to a buffered channel calls no user code.
func (e *emitter) emit(evt Event) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for ch := range e.listeners {
		select {
		case ch <- evt:
		default:
		}
	}
}
