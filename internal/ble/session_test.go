package ble

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"niemandsland/internal/blelink"
	"niemandsland/internal/click"
	"niemandsland/internal/ftms"
)

// These tests drive the session through the blelink Fake central, the same
// way the browser tests drive ble.js through a fake GATT device. Timeouts
// are shortened through the Session fields.

const trainerID = "AA:BB:CC:DD:EE:FF"

// trainerChars builds a fake trainer connection with the FTMS service, the
// device info service and scripted characteristic values.
func trainerChars(conn *blelink.FakeConn) map[string]*blelink.FakeChar {
	chars := map[string]*blelink.FakeChar{}
	add := func(service string, short uint16, value []byte) *blelink.FakeChar {
		c := &blelink.FakeChar{Value: value}
		conn.Chars[service+"/"+blelink.UUID16(short)] = c
		chars[blelink.UUID16(short)] = c
		return c
	}
	ftmsSvc := blelink.UUID16(ftms.ServiceFTMS)
	// Machine: cadence, power measurement. Target: resistance, power,
	// indoor bike simulation. The same bytes as the ftms.js fixture.
	add(ftmsSvc, ftms.CharFeature, []byte{0x02, 0x40, 0x00, 0x00, 0x0c, 0x20, 0x00, 0x00})
	add(ftmsSvc, ftms.CharInclinationRange, []byte{0x9c, 0xff, 0x3c, 0x00, 0x01, 0x00})
	add(ftmsSvc, ftms.CharPowerRange, []byte{0x00, 0x00, 0xd0, 0x07, 0x01, 0x00})
	add(ftmsSvc, ftms.CharSpeedRange, []byte{0x00, 0x00, 0x40, 0x1f, 0x0a, 0x00})
	add(ftmsSvc, ftms.CharResistanceRange, []byte{0x00, 0x64, 0x01})
	add(ftmsSvc, ftms.CharIndoorBikeData, nil)
	add(ftmsSvc, ftms.CharStatus, nil)
	add(ftmsSvc, ftms.CharTrainingStatus, nil)
	add(ftmsSvc, ftms.CharControlPoint, nil)
	add(blelink.UUID16(ftms.ServiceDeviceInfo), ftms.CharManufacturerName, []byte("TestMaker\x00"))
	add(blelink.UUID16(ftms.ServiceDeviceInfo), ftms.CharModelNumber, []byte("T-1000\x00"))
	add(blelink.UUID16(ftms.ServiceDeviceInfo), ftms.CharFirmwareRevision, []byte("1.2.3\x00"))
	return chars
}

// answerControl makes every control point write succeed with an indication
// echoing the request op.
func answerControl(cp *blelink.FakeChar) {
	cp.OnWrite = func(p []byte) {
		cp.Notify([]byte{0x80, p[0], 0x01})
	}
}

func newTestSession(f *blelink.Fake) *Session {
	s := NewSession(f)
	s.ResponseTimeout = 100 * time.Millisecond
	s.ConnectTimeout = time.Second
	s.ReconnectDelays = []time.Duration{10 * time.Millisecond, 20 * time.Millisecond}
	return s
}

// waitFor polls cond until it holds or the timeout ends.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func slotState(s *Session, kind string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.slots[kind].State
}

// nextEvent reads events until one of the wanted type arrives.
func nextEvent(t *testing.T, ch chan Event, want string) Event {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		select {
		case e := <-ch:
			if e.Type == want {
				return e
			}
		case <-deadline:
			t.Fatalf("timed out waiting for %s event", want)
		}
	}
}

func TestTrainerConnectAndControl(t *testing.T) {
	f := blelink.NewFake()
	conn := blelink.NewFakeConn()
	chars := trainerChars(conn)
	answerControl(chars[blelink.UUID16(ftms.CharControlPoint)])
	f.Conns[trainerID] = conn
	f.Devices = []blelink.Device{{ID: trainerID, Name: "TestTrainer"}}

	s := newTestSession(f)
	defer s.Close()

	// A scan learns the device name for the connect.
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	devices, err := s.Scan(ctx, blelink.UUID16(ftms.ServiceFTMS))
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(devices) != 1 || devices[0].Name != "TestTrainer" {
		t.Fatalf("devices = %v", devices)
	}

	if err := s.Connect("trainer", trainerID); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	if state := slotState(s, "trainer"); state != StateOn {
		t.Fatalf("state = %q, want on", state)
	}
	if !s.HasControl() {
		t.Error("control not held after connect")
	}

	// The connect wrote Request Control and got its indication.
	cp := chars[blelink.UUID16(ftms.CharControlPoint)]
	writes := cp.Writes()
	if len(writes) != 1 || writes[0][0] != ftms.OpRequestControl {
		t.Fatalf("control writes = %x", writes)
	}

	// The slot snapshot carries what the browser mirror needs.
	s.mu.Lock()
	d := s.slots["trainer"]
	if d.Name != "TestTrainer" {
		t.Errorf("name = %q", d.Name)
	}
	if !d.ControlPoint {
		t.Error("control point not reported")
	}
	if d.Features == nil || !d.Features.Target["indoor bike simulation"] || !d.Features.Target["power target"] {
		t.Errorf("features = %+v", d.Features)
	}
	if d.Info["manufacturer"] != "TestMaker" || d.Info["model"] != "T-1000" {
		t.Errorf("info = %v", d.Info)
	}
	if d.Ranges["power"] == nil {
		t.Error("power range missing")
	}
	s.mu.Unlock()

	// A control operation writes the FTMS packet and resolves on the
	// indication.
	if err := s.Control("setPower", ControlArgs{Watts: 200}); err != nil {
		t.Fatalf("setPower: %v", err)
	}
	writes = cp.Writes()
	if len(writes) != 2 || writes[1][0] != ftms.OpSetTargetPower || writes[1][1] != 0xc8 {
		t.Fatalf("writes = %x", writes)
	}
	if err := s.Control("setSimulation", ControlArgs{Grade: 3.25, Crr: 0.004, Cw: 0.33}); err != nil {
		t.Fatalf("setSimulation: %v", err)
	}
	writes = cp.Writes()
	want := ftms.SetSimulationParameters(0, 3.25, 0.004, 0.33)
	if len(writes) != 3 || string(writes[2]) != string(want) {
		t.Fatalf("simulation write = %x, want %x", writes[2], want)
	}

	// A bike notification reaches the event stream parsed. Flags 0x41: the
	// more-data bit hides the speed, bit 6 carries the power.
	ch, cancelEvents := s.Subscribe()
	defer cancelEvents()
	chars[blelink.UUID16(ftms.CharIndoorBikeData)].Notify([]byte{0x41, 0x00, 0xfa, 0x00})
	e := nextEvent(t, ch, "bike")
	bike := e.Data.(BikeEvent)
	if bike.Data.Power == nil || *bike.Data.Power != 250 {
		t.Errorf("bike power = %v", bike.Data.Power)
	}
	if bike.Raw != "41 00 fa 00" {
		t.Errorf("bike raw = %q", bike.Raw)
	}
}

func TestControlTimeoutQuarantinesAndReconnects(t *testing.T) {
	f := blelink.NewFake()
	first := blelink.NewFakeConn()
	trainerChars(first)
	// No OnWrite: the trainer never answers.
	second := blelink.NewFakeConn()
	chars2 := trainerChars(second)
	cp2 := chars2[blelink.UUID16(ftms.CharControlPoint)]
	answerControl(cp2)
	conns := []*blelink.FakeConn{first, second}
	var calls atomic.Int32
	f.SetNewConn(func(id string) *blelink.FakeConn {
		i := int(calls.Add(1)) - 1
		if i >= len(conns) {
			i = len(conns) - 1
		}
		return conns[i]
	})

	s := newTestSession(f)
	defer s.Close()
	// The unanswered Request Control fails like ble.js's openTrainer lets
	// it fail: the connect itself returns, the timeout quarantines the link
	// and the reconnect follows.
	_ = s.Connect("trainer", trainerID)
	waitFor(t, "reconnect", func() bool { return calls.Load() >= 2 })
	waitFor(t, "state on", func() bool { return slotState(s, "trainer") == StateOn })
	if !s.HasControl() {
		t.Error("control not held after reconnect")
	}

	// Now the connected trainer stops answering mid-ride: the command
	// fails with "no response" and the link is quarantined.
	cp2.SetOnWrite(nil)
	if err := s.Control("reset", ControlArgs{}); err == nil || err.Error() != "no response" {
		t.Fatalf("reset err = %v, want no response", err)
	}
	if s.HasControl() {
		t.Error("control still held after quarantine")
	}

	// A third, answering trainer takes over on the reconnect.
	third := blelink.NewFakeConn()
	chars3 := trainerChars(third)
	answerControl(chars3[blelink.UUID16(ftms.CharControlPoint)])
	f.SetNewConn(func(id string) *blelink.FakeConn { return third })
	waitFor(t, "state on after quarantine", func() bool { return slotState(s, "trainer") == StateOn })
	waitFor(t, "control after quarantine", func() bool { return s.HasControl() })
}

func TestLinkDropReconnects(t *testing.T) {
	f := blelink.NewFake()
	var mu sync.Mutex
	var conns []*blelink.FakeConn
	f.SetNewConn(func(id string) *blelink.FakeConn {
		conn := blelink.NewFakeConn()
		chars := trainerChars(conn)
		answerControl(chars[blelink.UUID16(ftms.CharControlPoint)])
		mu.Lock()
		conns = append(conns, conn)
		mu.Unlock()
		return conn
	})
	s := newTestSession(f)
	defer s.Close()
	if err := s.Connect("trainer", trainerID); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	mu.Lock()
	first := conns[0]
	n := len(conns)
	mu.Unlock()
	if n != 1 {
		t.Fatalf("conns = %d", n)
	}

	first.Drop()
	waitFor(t, "reconnect after drop", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(conns) >= 2
	})
	waitFor(t, "state on", func() bool { return slotState(s, "trainer") == StateOn })
	if !s.HasControl() {
		t.Error("control not held after drop reconnect")
	}
}

func TestDisconnectResetsTrainer(t *testing.T) {
	f := blelink.NewFake()
	conn := blelink.NewFakeConn()
	chars := trainerChars(conn)
	cp := chars[blelink.UUID16(ftms.CharControlPoint)]
	answerControl(cp)
	f.Conns[trainerID] = conn

	s := newTestSession(f)
	defer s.Close()
	if err := s.Connect("trainer", trainerID); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	s.Disconnect("trainer")
	waitFor(t, "state off", func() bool { return slotState(s, "trainer") == StateOff })
	if s.HasControl() {
		t.Error("control still held after disconnect")
	}
	// The reset went out before the link closed.
	writes := cp.Writes()
	if len(writes) < 2 || writes[len(writes)-1][0] != ftms.OpReset {
		t.Fatalf("writes = %x, want a final reset", writes)
	}
	if conn.Disconnects() == 0 {
		t.Error("link never disconnected")
	}
}

func TestStatusControlLostReRequests(t *testing.T) {
	f := blelink.NewFake()
	conn := blelink.NewFakeConn()
	chars := trainerChars(conn)
	cp := chars[blelink.UUID16(ftms.CharControlPoint)]
	answerControl(cp)
	f.Conns[trainerID] = conn

	s := newTestSession(f)
	defer s.Close()
	if err := s.Connect("trainer", trainerID); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	if !s.HasControl() {
		t.Fatal("control not held")
	}
	// The trainer takes the control back on the status characteristic.
	chars[blelink.UUID16(ftms.CharStatus)].Notify([]byte{0xff})
	waitFor(t, "control re-requested", func() bool {
		writes := cp.Writes()
		return len(writes) >= 2 && writes[len(writes)-1][0] == ftms.OpRequestControl
	})
	waitFor(t, "control held again", func() bool { return s.HasControl() })
}

func TestClickHandshakeAndPresses(t *testing.T) {
	f := blelink.NewFake()
	conn := blelink.NewFakeConn()
	service := click.ServicePrimary
	async := &blelink.FakeChar{}
	syncTx := &blelink.FakeChar{}
	syncRx := &blelink.FakeChar{}
	conn.Chars[service+"/"+click.CharAsync] = async
	conn.Chars[service+"/"+click.CharSyncTX] = syncTx
	conn.Chars[service+"/"+click.CharSyncRX] = syncRx
	// Answer the RideOn handshake with a v2 reply.
	syncRx.OnWrite = func(p []byte) {
		if len(p) == len(click.RideOn) && string(p) == string(click.RideOn) {
			syncTx.Notify(append(append([]byte{}, click.RideOn...), 0x02, 0x03))
		}
	}
	f.Conns["CC:DD:EE:FF:00:11"] = conn

	s := newTestSession(f)
	defer s.Close()
	if err := s.Connect("click", "CC:DD:EE:FF:00:11"); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	if state := slotState(s, "click"); state != StateOn {
		t.Fatalf("state = %q", state)
	}
	s.mu.Lock()
	version := s.slots["click"].clickVersion
	s.mu.Unlock()
	if version != "v2" {
		t.Errorf("clickVersion = %q, want v2", version)
	}
	// The v2 finalize write followed the handshake.
	writes := syncRx.Writes()
	if len(writes) != 2 || string(writes[1]) != string(click.V2Finalize) {
		t.Fatalf("syncRx writes = %x", writes)
	}

	// Button presses arrive as click events, one per edge.
	ch, cancelEvents := s.Subscribe()
	defer cancelEvents()
	v2Plus := []byte{0x23, 0x08, 0xff, 0xdf, 0xff, 0xff, 0x0f}
	v2Idle := []byte{0x23, 0x08, 0xff, 0xff, 0xff, 0xff, 0x0f}
	async.Notify(v2Plus)
	async.Notify(v2Plus) // held repeat: no second press
	async.Notify(v2Idle)
	async.Notify(v2Plus)
	var presses []string
	for i := 0; i < 2; i++ {
		e := nextEvent(t, ch, "click")
		presses = append(presses, e.Data.(ClickEvent).Button)
	}
	// No third press may follow the held repeat.
	select {
	case e := <-ch:
		if e.Type == "click" {
			t.Errorf("unexpected extra click event: %+v", e.Data)
		}
	case <-time.After(50 * time.Millisecond):
	}
	if len(presses) != 2 || presses[0] != "plus" || presses[1] != "plus" {
		t.Errorf("presses = %v, want [plus plus]", presses)
	}
}

func TestClickHandshakeTimeout(t *testing.T) {
	f := blelink.NewFake()
	conn := blelink.NewFakeConn()
	service := click.ServicePrimary
	conn.Chars[service+"/"+click.CharAsync] = &blelink.FakeChar{}
	conn.Chars[service+"/"+click.CharSyncTX] = &blelink.FakeChar{}
	conn.Chars[service+"/"+click.CharSyncRX] = &blelink.FakeChar{}
	f.Conns["CC:DD:EE:FF:00:11"] = conn

	s := newTestSession(f)
	defer s.Close()
	err := s.Connect("click", "CC:DD:EE:FF:00:11")
	if err == nil || !strings.Contains(err.Error(), "no answer from the Zwift Click") {
		t.Fatalf("err = %v", err)
	}
	if state := slotState(s, "click"); state != StateError {
		t.Errorf("state = %q, want error", state)
	}
}

func TestScanFiltersByService(t *testing.T) {
	f := blelink.NewFake()
	f.Devices = []blelink.Device{
		{ID: "1", Name: "Trainer", Services: []string{blelink.UUID16(ftms.ServiceFTMS)}},
		{ID: "2", Name: "Strap", Services: []string{blelink.UUID16(ftms.ServiceHeartRate)}},
		{ID: "3", Name: "Unknown"},
	}
	s := newTestSession(f)
	defer s.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	devices, err := s.Scan(ctx, blelink.UUID16(ftms.ServiceFTMS))
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(devices) != 2 {
		t.Fatalf("devices = %v, want the trainer and the unknown one", devices)
	}
	for _, d := range devices {
		if d.ID == "2" {
			t.Error("heart rate strap passed the FTMS filter")
		}
	}
}

func TestConnectRefusesSharedDevice(t *testing.T) {
	f := blelink.NewFake()
	conn := blelink.NewFakeConn()
	trainerChars(conn)
	f.Conns[trainerID] = conn
	f.SetNewConn(func(id string) *blelink.FakeConn { return conn })

	s := newTestSession(f)
	defer s.Close()
	// A click slot already wants this device.
	s.mu.Lock()
	s.slots["click"].WantReconnect = true
	s.slots["click"].ID = trainerID
	s.mu.Unlock()
	err := s.Connect("trainer", trainerID)
	if err == nil || !strings.Contains(err.Error(), "already connected") {
		t.Fatalf("err = %v, want already connected", err)
	}
}

func TestControlRefusedWithoutTrainer(t *testing.T) {
	f := blelink.NewFake()
	s := newTestSession(f)
	defer s.Close()
	err := s.Control("setPower", ControlArgs{Watts: 100})
	if err == nil || !strings.Contains(err.Error(), "not ready") {
		t.Fatalf("err = %v, want not ready", err)
	}
	if err := s.Control("bogus", ControlArgs{}); err == nil || !strings.Contains(err.Error(), "unknown control op") {
		t.Fatalf("err = %v, want unknown op", err)
	}
}

func TestSnapshotCoversEverySlot(t *testing.T) {
	f := blelink.NewFake()
	s := newTestSession(f)
	defer s.Close()
	events := s.Snapshot()
	if len(events) != 7 { // six slots + control
		t.Fatalf("snapshot events = %d", len(events))
	}
	var kinds []string
	for _, e := range events {
		if e.Type == "device" {
			kinds = append(kinds, e.Data.(DeviceEvent).Kind)
		}
	}
	if len(kinds) != 6 {
		t.Errorf("kinds = %v", kinds)
	}
}

func TestConnectUnknownSlot(t *testing.T) {
	f := blelink.NewFake()
	s := newTestSession(f)
	defer s.Close()
	if err := s.Connect("toaster", "id"); err == nil {
		t.Error("unknown slot accepted")
	}
}

func TestConnectFailureReturnsError(t *testing.T) {
	f := blelink.NewFake()
	conn := blelink.NewFakeConn()
	trainerChars(conn)
	// Without the required indoor bike data characteristic the setup fails.
	delete(conn.Chars, blelink.UUID16(ftms.ServiceFTMS)+"/"+blelink.UUID16(ftms.CharIndoorBikeData))
	f.Conns[trainerID] = conn

	s := newTestSession(f)
	defer s.Close()
	// The teardown must not race the error path into reporting success.
	if err := s.Connect("trainer", trainerID); err == nil {
		t.Fatal("connect without indoor bike data succeeded")
	}
	if state := slotState(s, "trainer"); state != StateError {
		t.Errorf("state = %q, want error", state)
	}
	s.mu.Lock()
	want := s.slots["trainer"].WantReconnect
	s.mu.Unlock()
	if want {
		t.Error("WantReconnect still set after failed connect")
	}
	// No reconnect may follow a manual connect failure.
	time.Sleep(50 * time.Millisecond)
	if state := slotState(s, "trainer"); state != StateError {
		t.Errorf("state changed to %q after failed connect", state)
	}
}

// A transport error (BlueZ, D-Bus) must not reach the device event; the
// slot reports a fixed message while the returned error keeps the detail
// for the server log (issue #103).
func TestConnectFailureHidesTransportText(t *testing.T) {
	const detail = "blelink: connect AA:BB:CC:DD:EE:FF: org.bluez.Error.Failed: /run/dbus/system_bus_socket"
	f := blelink.NewFake()
	f.ConnectErr = errors.New(detail)
	s := newTestSession(f)
	defer s.Close()
	err := s.Connect("trainer", trainerID)
	if err == nil || !strings.Contains(err.Error(), detail) {
		t.Fatalf("Connect error = %v, want the transport text", err)
	}
	s.mu.Lock()
	got := s.slots["trainer"].Error
	s.mu.Unlock()
	if strings.Contains(got, "blelink") || strings.Contains(got, "/run/dbus") {
		t.Errorf("slot error = %q, leaks transport text", got)
	}
	if got != "The device could not be connected." {
		t.Errorf("slot error = %q, want the fixed message", got)
	}
}

func TestScanNameCacheBounded(t *testing.T) {
	f := blelink.NewFake()
	for i := 0; i < maxCachedNames+10; i++ {
		f.Devices = append(f.Devices, blelink.Device{
			ID:   fmt.Sprintf("ID-%d", i),
			Name: fmt.Sprintf("Dev %d", i),
		})
	}
	s := newTestSession(f)
	defer s.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := s.Scan(ctx, ""); err != nil {
		t.Fatalf("Scan: %v", err)
	}
	s.mu.Lock()
	n := len(s.names)
	s.mu.Unlock()
	if n > maxCachedNames {
		t.Errorf("names cache = %d entries, want <= %d", n, maxCachedNames)
	}
}

func TestDeviceEventsCarryIndependentMaps(t *testing.T) {
	f := blelink.NewFake()
	conn := blelink.NewFakeConn()
	chars := trainerChars(conn)
	answerControl(chars[blelink.UUID16(ftms.CharControlPoint)])
	f.Conns[trainerID] = conn

	s := newTestSession(f)
	defer s.Close()
	ch, cancel := s.Subscribe()
	defer cancel()
	if err := s.Connect("trainer", trainerID); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	// Keep the Info map of the emitted trainer-on event.
	var info map[string]any
	deadline := time.Now().Add(2 * time.Second)
	for info == nil && time.Now().Before(deadline) {
		select {
		case e := <-ch:
			if e.Type == "device" {
				dev := e.Data.(DeviceEvent)
				if dev.Kind == "trainer" && dev.State == StateOn {
					info = dev.Info
				}
			}
		default:
			time.Sleep(5 * time.Millisecond)
		}
	}
	if info == nil {
		t.Fatal("no trainer device event")
	}
	// Mutating the slot afterwards must not change the emitted event: the
	// SSE handler marshals events without the session lock.
	s.mu.Lock()
	s.slots["trainer"].Info["battery"] = 42
	s.mu.Unlock()
	if _, ok := info["battery"]; ok {
		t.Error("emitted event shares the slot's Info map")
	}
}
