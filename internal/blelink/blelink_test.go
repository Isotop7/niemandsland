package blelink

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestUUID16(t *testing.T) {
	if got := UUID16(0x2ad9); got != "00002ad9-0000-1000-8000-00805f9b34fb" {
		t.Errorf("UUID16(0x2ad9) = %q", got)
	}
	if got := UUID16(0x1826); got != "00001826-0000-1000-8000-00805f9b34fb" {
		t.Errorf("UUID16(0x1826) = %q", got)
	}
}

func TestFakeScanReportsDevicesUntilContextEnds(t *testing.T) {
	f := NewFake()
	f.Devices = []Device{{ID: "AA:BB:CC:DD:EE:FF", Name: "Trainer", RSSI: -50}}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	var seen []Device
	if err := f.Scan(ctx, func(d Device) { seen = append(seen, d) }); err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(seen) != 1 || seen[0].Name != "Trainer" {
		t.Errorf("seen = %v", seen)
	}
	if f.Scans() != 1 {
		t.Errorf("scans = %d", f.Scans())
	}
}

func TestFakeScanError(t *testing.T) {
	f := NewFake()
	f.ScanErr = errors.New("scan failed")
	err := f.Scan(context.Background(), func(Device) {})
	if err == nil || err.Error() != "scan failed" {
		t.Errorf("err = %v", err)
	}
}

func TestFakeConnectAndChar(t *testing.T) {
	f := NewFake()
	conn := NewFakeConn()
	ch := &FakeChar{Value: []byte{0x01, 0x02}}
	conn.Chars[UUID16(0x1826)+"/"+UUID16(0x2ad9)] = ch
	f.Conns["AA:BB:CC:DD:EE:FF"] = conn

	got, err := f.Connect(context.Background(), "AA:BB:CC:DD:EE:FF")
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	if len(f.Opened()) != 1 {
		t.Errorf("opened = %v", f.Opened())
	}
	c, err := got.Char(UUID16(0x1826), UUID16(0x2ad9))
	if err != nil {
		t.Fatalf("Char: %v", err)
	}
	v, err := c.Read()
	if err != nil || len(v) != 2 || v[0] != 0x01 {
		t.Errorf("Read = %v, %v", v, err)
	}
	if err := c.Write([]byte{0x00}); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if writes := ch.Writes(); len(writes) != 1 || writes[0][0] != 0x00 {
		t.Errorf("writes = %v", writes)
	}

	// Notifications reach the subscriber.
	var got16 []byte
	if err := c.Subscribe(func(p []byte) { got16 = p }); err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	ch.Notify([]byte{0x80, 0x00, 0x01})
	if len(got16) != 3 || got16[0] != 0x80 {
		t.Errorf("notification = %v", got16)
	}
	if err := c.Unsubscribe(); err != nil {
		t.Fatalf("Unsubscribe: %v", err)
	}
	ch.Notify([]byte{0x80})
	if len(got16) != 3 {
		t.Errorf("notification after unsubscribe = %v", got16)
	}

	// Unknown characteristic and unknown device fail.
	if _, err := got.Char(UUID16(0x1826), UUID16(0x2ada)); !errors.Is(err, ErrNotFound) {
		t.Errorf("Char err = %v, want ErrNotFound", err)
	}
	if _, err := f.Connect(context.Background(), "11:22:33:44:55:66"); err == nil {
		t.Error("connect to unknown device succeeded")
	}
}

func TestFakeConnDropAndDisconnect(t *testing.T) {
	conn := NewFakeConn()
	select {
	case <-conn.Done():
		t.Fatal("Done closed before any drop")
	default:
	}
	conn.Drop()
	select {
	case <-conn.Done():
	case <-time.After(time.Second):
		t.Fatal("Done not closed after Drop")
	}
	// A second drop or a disconnect does not panic on the closed channel.
	conn.Drop()
	if err := conn.Disconnect(); err != nil {
		t.Errorf("Disconnect: %v", err)
	}
	if conn.Disconnects() != 1 {
		t.Errorf("disconnects = %d", conn.Disconnects())
	}
}

func TestFakeProbeError(t *testing.T) {
	f := NewFake()
	f.ProbeErr = errors.New("no bus")
	if err := f.Probe(); err == nil || err.Error() != "no bus" {
		t.Errorf("Probe err = %v", err)
	}
}
