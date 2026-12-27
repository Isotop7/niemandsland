// Package blelink is the Bluetooth LE central the server uses in --ble server
// mode (issue #86). It hides the platform stack behind a small interface:
// probe the adapter, scan for peripherals, connect, and read, write and
// subscribe to GATT characteristics. Notifications and indications both
// arrive through Subscribe; waiting for a control point indication and
// matching it to its request op is the session's job (internal/ble).
//
// The Linux implementation talks to BlueZ over D-Bus through
// tinygo.org/x/bluetooth. Tests inject the Fake central, the same way the
// server tests inject HTTP fakes, so no test needs a Bluetooth adapter.
package blelink

import (
	"context"
	"errors"
	"fmt"
)

// ErrNotFound is returned when a service or characteristic is not present on
// the connected peripheral.
var ErrNotFound = errors.New("blelink: service or characteristic not found")

// Device is one peripheral found during a scan. ID is the stable identifier
// Connect expects (the MAC address on BlueZ). Services lists the advertised
// service UUIDs when the stack parsed them; it may be empty.
type Device struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	RSSI     int      `json:"rssi"`
	Services []string `json:"services,omitempty"`
}

// Central is the Bluetooth LE central role.
type Central interface {
	// Probe reports whether the adapter stack answers and an adapter is
	// powered. The CLI's auto mode uses it to decide between browser and
	// server BLE, and logs the error when it falls back.
	Probe() error

	// Scan calls fn for every peripheral seen until ctx ends or the scan
	// fails. A ctx cancellation stops the scan and returns the scan's own
	// result (nil on a clean stop). fn runs on the scan goroutine and must
	// not block.
	Scan(ctx context.Context, fn func(Device)) error

	// Connect opens a connection to the device with the given ID.
	Connect(ctx context.Context, id string) (Conn, error)
}

// Conn is one connected peripheral.
type Conn interface {
	// Char returns the characteristic charUUID within serviceUUID, discovering
	// services and characteristics on first use. UUIDs are canonical
	// 128-bit strings; UUID16 expands the 16-bit SIG form.
	Char(serviceUUID, charUUID string) (Char, error)

	// Disconnect closes the link and closes Done.
	Disconnect() error

	// Done is closed when the link drops, whether by Disconnect or by the
	// peripheral going out of range.
	Done() <-chan struct{}
}

// Char is one GATT characteristic.
type Char interface {
	// Read reads the current value.
	Read() ([]byte, error)

	// Write writes a value with response.
	Write(p []byte) error

	// WriteCommand writes a value without response. Characteristics that
	// only offer the write-without-response property (the Click handshake
	// characteristic among them) need this form.
	WriteCommand(p []byte) error

	// Subscribe delivers notifications and indications to fn until
	// Unsubscribe. fn runs on a stack goroutine and must not block.
	Subscribe(fn func(p []byte)) error

	// Unsubscribe stops the delivery started by Subscribe.
	Unsubscribe() error
}

// UUID16 expands a 16-bit Bluetooth SIG UUID to its canonical 128-bit form.
func UUID16(short uint16) string {
	return fmt.Sprintf("0000%04x-0000-1000-8000-00805f9b34fb", short)
}

// New returns the platform central for the named adapter (hci0 when
// empty): BlueZ over D-Bus on Linux, an unsupported stub elsewhere.
func New(adapterID string) Central {
	return newPlatform(adapterID)
}
