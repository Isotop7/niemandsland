//go:build linux

package blelink

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/godbus/dbus/v5"
	"tinygo.org/x/bluetooth"
)

// ErrNotFound is returned when a service or characteristic is not present on
// the connected peripheral.
var ErrNotFound = errors.New("blelink: service or characteristic not found")

// bluezCentral talks to BlueZ over the system D-Bus through tinygo's
// adapter. The host needs bluetoothd running and a D-Bus policy that allows
// sending to org.bluez (BlueZ >= 5.64 allows it by default).
type bluezCentral struct {
	id      string
	adapter *bluetooth.Adapter

	mu      sync.Mutex
	enabled bool
	bus     *dbus.Conn    // own connection for the probe and the drop watch
	scanSem chan struct{} // one scan at a time: BlueZ allows only one
}

// newPlatform returns the BlueZ central for the named adapter (hci0 when
// empty).
func newPlatform(adapterID string) Central {
	if adapterID == "" {
		adapterID = "hci0"
	}
	return &bluezCentral{
		id:      adapterID,
		adapter: bluetooth.NewAdapter(adapterID),
		scanSem: make(chan struct{}, 1),
	}
}

// enable connects to the system bus and activates the adapter, once.
func (c *bluezCentral) enable() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.enabled {
		return nil
	}
	if err := c.adapter.Enable(); err != nil {
		return fmt.Errorf("blelink: enable adapter: %w", err)
	}
	bus, err := dbus.SystemBus()
	if err != nil {
		return fmt.Errorf("blelink: system bus: %w", err)
	}
	c.bus = bus
	c.enabled = true
	return nil
}

// Probe reports whether BlueZ answers and the adapter is powered.
func (c *bluezCentral) Probe() error {
	if err := c.enable(); err != nil {
		return err
	}
	obj := c.bus.Object("org.bluez", dbus.ObjectPath("/org/bluez/"+c.id))
	v, err := obj.GetProperty("org.bluez.Adapter1.Powered")
	if err != nil {
		return fmt.Errorf("blelink: read adapter power: %w", err)
	}
	powered, ok := v.Value().(bool)
	if !ok || !powered {
		return errors.New("blelink: adapter is not powered")
	}
	return nil
}

// Scan implements Central.Scan.
func (c *bluezCentral) Scan(ctx context.Context, fn func(Device)) error {
	if err := c.enable(); err != nil {
		return err
	}
	// BlueZ runs one discovery at a time; a second caller (another tab
	// scanning) waits its turn instead of failing with tinygo's
	// errScanning. A caller whose context ends while waiting leaves
	// without scanning.
	select {
	case c.scanSem <- struct{}{}:
		defer func() { <-c.scanSem }()
	case <-ctx.Done():
		return ctx.Err()
	}
	done := make(chan error, 1)
	go func() {
		done <- c.adapter.Scan(func(_ *bluetooth.Adapter, r bluetooth.ScanResult) {
			var services []string
			for _, u := range r.ServiceUUIDs() {
				services = append(services, u.String())
			}
			fn(Device{
				ID:       r.Address.String(),
				Name:     r.LocalName(),
				RSSI:     int(r.RSSI),
				Services: services,
			})
		})
	}()
	select {
	case <-ctx.Done():
		// StopScan makes the Scan call return; wait for it so no callback
		// runs after Scan returns. A stop error means the scan already
		// ended, which the wait below observes.
		stopErr := c.adapter.StopScan()
		scanErr := <-done
		if stopErr != nil {
			return fmt.Errorf("blelink: stop scan: %w", stopErr)
		}
		return scanErr
	case err := <-done:
		return err
	}
}

// Connect implements Central.Connect.
func (c *bluezCentral) Connect(ctx context.Context, id string) (Conn, error) {
	if err := c.enable(); err != nil {
		return nil, err
	}
	mac, err := bluetooth.ParseMAC(id)
	if err != nil {
		return nil, fmt.Errorf("blelink: bad device id %q: %w", id, err)
	}
	address := bluetooth.Address{MACAddress: bluetooth.MACAddress{MAC: mac}}

	// tinygo's Linux Connect has no timeout of its own, so bound it with the
	// context here. A connect that succeeds after the context ended is
	// disconnected again instead of leaking a link.
	type result struct {
		dev bluetooth.Device
		err error
	}
	res := make(chan result, 1)
	go func() {
		dev, err := c.adapter.Connect(address, bluetooth.ConnectionParams{})
		res <- result{dev: dev, err: err}
	}()
	select {
	case <-ctx.Done():
		// tinygo's Linux Connect has no timeout of its own, so bound it with
		// the context here. A connect that succeeds after the context ended
		// is disconnected again instead of leaking a link. The cleanup
		// goroutine waits on res: BlueZ bounds its own connection attempts
		// (the D-Bus call returns), so it terminates in practice.
		go func() {
			if r := <-res; r.err == nil {
				_ = r.dev.Disconnect()
			}
		}()
		return nil, ctx.Err()
	case r := <-res:
		if r.err != nil {
			return nil, fmt.Errorf("blelink: connect %s: %w", id, r.err)
		}
		conn := &bluezConn{
			central:  c,
			device:   r.dev,
			path:     dbus.ObjectPath("/org/bluez/" + c.id + "/dev_" + strings.ReplaceAll(id, ":", "_")),
			done:     make(chan struct{}),
			services: map[string]bluetooth.DeviceService{},
			chars:    map[string]*bluezChar{},
		}
		go conn.watchDrop()
		return conn, nil
	}
}

// bluezConn is one BlueZ device connection.
type bluezConn struct {
	central *bluezCentral
	device  bluetooth.Device
	path    dbus.ObjectPath

	done     chan struct{}
	doneOnce sync.Once

	mu       sync.Mutex
	services map[string]bluetooth.DeviceService
	chars    map[string]*bluezChar
}

// watchDrop closes Done when BlueZ reports the device as disconnected.
func (c *bluezConn) watchDrop() {
	sig := make(chan *dbus.Signal, 16)
	c.central.bus.Signal(sig)
	defer c.central.bus.RemoveSignal(sig)
	match := []dbus.MatchOption{
		dbus.WithMatchInterface("org.freedesktop.DBus.Properties"),
		dbus.WithMatchMember("PropertiesChanged"),
		dbus.WithMatchArg(0, "org.bluez.Device1"),
	}
	if err := c.central.bus.AddMatchSignal(match...); err != nil {
		return
	}
	defer func() { _ = c.central.bus.RemoveMatchSignal(match...) }()
	for s := range sig {
		if s.Path != c.path || len(s.Body) < 2 {
			continue
		}
		changes, ok := s.Body[1].(map[string]dbus.Variant)
		if !ok {
			continue
		}
		if v, ok := changes["Connected"]; ok {
			if connected, ok := v.Value().(bool); ok && !connected {
				c.doneOnce.Do(func() { close(c.done) })
				return
			}
		}
	}
}

// Char implements Conn.Char.
func (c *bluezConn) Char(serviceUUID, charUUID string) (Char, error) {
	key := serviceUUID + "/" + charUUID
	c.mu.Lock()
	defer c.mu.Unlock()
	if ch, ok := c.chars[key]; ok {
		return ch, nil
	}
	svc, ok := c.services[serviceUUID]
	if !ok {
		uuid, err := bluetooth.ParseUUID(serviceUUID)
		if err != nil {
			return nil, fmt.Errorf("blelink: bad service UUID %q: %w", serviceUUID, err)
		}
		services, err := c.device.DiscoverServices([]bluetooth.UUID{uuid})
		if err != nil {
			return nil, fmt.Errorf("blelink: discover service %s: %w", serviceUUID, err)
		}
		if len(services) == 0 {
			return nil, ErrNotFound
		}
		svc = services[0]
		c.services[serviceUUID] = svc
	}
	uuid, err := bluetooth.ParseUUID(charUUID)
	if err != nil {
		return nil, fmt.Errorf("blelink: bad characteristic UUID %q: %w", charUUID, err)
	}
	chars, err := svc.DiscoverCharacteristics([]bluetooth.UUID{uuid})
	if err != nil {
		return nil, fmt.Errorf("blelink: discover characteristic %s: %w", charUUID, err)
	}
	if len(chars) == 0 {
		return nil, ErrNotFound
	}
	ch := &bluezChar{ch: &chars[0]}
	c.chars[key] = ch
	return ch, nil
}

// Disconnect implements Conn.Disconnect.
func (c *bluezConn) Disconnect() error {
	err := c.device.Disconnect()
	c.doneOnce.Do(func() { close(c.done) })
	return err
}

// Done implements Conn.Done.
func (c *bluezConn) Done() <-chan struct{} {
	return c.done
}

// bluezChar is one BlueZ GATT characteristic.
type bluezChar struct {
	ch *bluetooth.DeviceCharacteristic
}

// Read implements Char.Read.
func (c *bluezChar) Read() ([]byte, error) {
	buf := make([]byte, 1024)
	n, err := c.ch.Read(buf)
	if err != nil {
		return nil, err
	}
	return buf[:n], nil
}

// Write implements Char.Write.
func (c *bluezChar) Write(p []byte) error {
	_, err := c.ch.Write(p)
	return err
}

// WriteCommand implements Char.WriteCommand.
func (c *bluezChar) WriteCommand(p []byte) error {
	_, err := c.ch.WriteWithoutResponse(p)
	return err
}

// Subscribe implements Char.Subscribe. BlueZ StartNotify delivers both
// notifications and indications through the Value property.
func (c *bluezChar) Subscribe(fn func(p []byte)) error {
	return c.ch.EnableNotifications(fn)
}

// Unsubscribe implements Char.Unsubscribe.
func (c *bluezChar) Unsubscribe() error {
	return c.ch.EnableNotifications(nil)
}
