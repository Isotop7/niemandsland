package ble

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"niemandsland/internal/blelink"
	"niemandsland/internal/click"
	"niemandsland/internal/ftms"
)

// Slot states, mirroring the states ble.js puts on its device objects.
const (
	StateOff        = "off"
	StateConnecting = "connecting"
	StateOn         = "on"
	StateError      = "error"
	StateSleeping   = "sleeping"
)

const (
	// defaultResponseTimeout bounds a control point exchange and the Click
	// handshake reply, like ble.js's RESPONSE_TIMEOUT.
	defaultResponseTimeout = 4 * time.Second
	// defaultConnectTimeout bounds one connection attempt.
	defaultConnectTimeout = 15 * time.Second
)

// defaultReconnectDelays is the backoff after a lost link; the last delay
// repeats forever so a trainer that wakes late reconnects without the rider.
var defaultReconnectDelays = []time.Duration{2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second, 30 * time.Second}

// PublicError is a session failure whose message is written for the rider
// and may leave the server. Everything else is a transport error (blelink:
// BlueZ, D-Bus) whose text is only for the log, so the HTTP layer and the
// device events answer with a fixed message instead (issue #103).
type PublicError struct {
	msg string
}

func (e *PublicError) Error() string { return e.msg }

// publicErr builds a PublicError from a format string.
func publicErr(format string, a ...any) error {
	return &PublicError{msg: fmt.Sprintf(format, a...)}
}

// errStale aborts an attempt whose link was replaced while it worked.
var errStale = errors.New("connection superseded")

// maxCachedNames bounds the device-name cache learned from scans.
const maxCachedNames = 64

// Service and characteristic UUIDs in the canonical 128-bit form blelink
// expects.
var (
	ftmsService       = blelink.UUID16(ftms.ServiceFTMS)
	deviceInfoService = blelink.UUID16(ftms.ServiceDeviceInfo)
	batteryService    = blelink.UUID16(ftms.ServiceBattery)
	hrService         = blelink.UUID16(ftms.ServiceHeartRate)
	cscService        = blelink.UUID16(ftms.ServiceCSC)
	powerService      = blelink.UUID16(ftms.ServicePower)
)

func charUUID(short uint16) string {
	return blelink.UUID16(short)
}

// Slot is one device slot: the trainer, a sensor or a Click puck.
type Slot struct {
	Kind  string
	Label string

	State        string
	Detail       string
	Error        string
	Name         string
	ID           string
	Info         map[string]any
	Features     *ftms.Features
	Ranges       map[string]any
	ControlPoint bool

	WantReconnect bool
	Attempts      int
	Gen           int
	Closing       bool

	conn    blelink.Conn
	control blelink.Char

	reconnectCancel context.CancelFunc

	// Click state.
	tracker      *click.Tracker
	clickReady   bool
	clickVersion string
	clickReply   chan string
}

// exchange is one open control point write waiting for its indication.
type exchange struct {
	op    byte
	gen   int
	ch    chan controlResult
	timer *time.Timer
}

// controlResult is the outcome of one control point exchange.
type controlResult struct {
	ok         bool
	timeout    bool
	resultName string
}

// requestCall deduplicates concurrent Request Control writes: callers share
// one exchange and one result, like ble.js's controlRequest promise.
type requestCall struct {
	done chan struct{}
	err  error
}

// Session owns every Bluetooth link of the server.
type Session struct {
	central blelink.Central
	ctx     context.Context
	cancel  context.CancelFunc

	// Timeouts and backoff are fields so tests can shorten them; the
	// defaults match ble.js.
	ResponseTimeout time.Duration
	ConnectTimeout  time.Duration
	ReconnectDelays []time.Duration

	mu         sync.Mutex
	slots      map[string]*Slot
	order      []string
	hasControl bool
	exchange   *exchange
	lastCSC    *ftms.CSCData
	names      map[string]string // device ID → name, learned from scans
	request    *requestCall

	// controlMu serializes control point exchanges: one write at a time,
	// each waiting for its indication before the next goes out.
	controlMu sync.Mutex
	requestMu sync.Mutex

	emit *emitter
}

// NewSession starts a session on the given central.
func NewSession(central blelink.Central) *Session {
	ctx, cancel := context.WithCancel(context.Background())
	s := &Session{
		central:         central,
		ctx:             ctx,
		cancel:          cancel,
		ResponseTimeout: defaultResponseTimeout,
		ConnectTimeout:  defaultConnectTimeout,
		ReconnectDelays: defaultReconnectDelays,
		slots:           map[string]*Slot{},
		names:           map[string]string{},
		emit:            newEmitter(),
	}
	for _, def := range []struct{ kind, label string }{
		{"trainer", "Trainer"},
		{"hr", "Heart rate"},
		{"csc", "Cadence"},
		{"power", "Power meter"},
		{"click", "Click"},
		{"click-2", "Click 2"},
	} {
		s.slots[def.kind] = &Slot{
			Kind:  def.kind,
			Label: def.label,
			State: StateOff,
			Info:  map[string]any{},
			Ranges: map[string]any{
				"inclination": nil, "power": nil, "speed": nil, "resistance": nil,
			},
		}
		s.order = append(s.order, def.kind)
	}
	return s
}

// Close stops every link and reconnect timer.
func (s *Session) Close() {
	s.cancel()
	s.mu.Lock()
	conns := make([]blelink.Conn, 0, len(s.slots))
	for _, d := range s.slots {
		if d.reconnectCancel != nil {
			d.reconnectCancel()
			d.reconnectCancel = nil
		}
		if d.conn != nil {
			conns = append(conns, d.conn)
			d.conn = nil
		}
		d.Gen++
	}
	s.mu.Unlock()
	for _, c := range conns {
		_ = c.Disconnect()
	}
}

// Subscribe returns the event stream and a cancel function.
func (s *Session) Subscribe() (chan Event, func()) {
	return s.emit.subscribe()
}

// Snapshot returns the current state as events, so a new event consumer
// starts from the full picture instead of waiting for the next change.
func (s *Session) Snapshot() []Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	events := make([]Event, 0, len(s.order)+1)
	for _, kind := range s.order {
		events = append(events, Event{Type: "device", Data: s.deviceEventLocked(s.slots[kind])})
	}
	events = append(events, Event{Type: "control", Data: ControlEvent{HasControl: s.hasControl}})
	return events
}

// HasControl reports whether the trainer holds the control point.
func (s *Session) HasControl() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hasControl
}

// Scan runs a scan until ctx ends and returns the devices seen, newest
// sighting per ID, sorted by name. serviceUUID filters by advertised
// service when set; devices whose stack reported no services stay visible
// because BlueZ may not have parsed their UUIDs yet.
func (s *Session) Scan(ctx context.Context, serviceUUID string) ([]blelink.Device, error) {
	seen := map[string]blelink.Device{}
	err := s.central.Scan(ctx, func(d blelink.Device) {
		s.mu.Lock()
		if d.Name != "" {
			// The cache only labels connects that follow a scan; bound it
			// so long-running servers cannot grow it without limit.
			if len(s.names) >= maxCachedNames {
				clear(s.names)
			}
			s.names[d.ID] = d.Name
		}
		s.mu.Unlock()
		if serviceUUID != "" && len(d.Services) > 0 && !hasService(d.Services, serviceUUID) {
			return
		}
		seen[d.ID] = d
	})
	if err != nil {
		return nil, err
	}
	out := make([]blelink.Device, 0, len(seen))
	for _, d := range seen {
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

func hasService(services []string, want string) bool {
	for _, u := range services {
		if strings.EqualFold(u, want) {
			return true
		}
	}
	return false
}

// Connect opens the slot's link to the device ID from a scan. It is the
// server-side counterpart of ble.js's manualConnect without the chooser.
func (s *Session) Connect(kind, id string) error {
	s.mu.Lock()
	d := s.slots[kind]
	if d == nil {
		s.mu.Unlock()
		return publicErr("unknown device slot %q", kind)
	}
	if d.State == StateConnecting {
		s.mu.Unlock()
		return nil
	}
	if d.State == StateOn && d.conn != nil {
		s.mu.Unlock()
		return nil
	}
	if d.reconnectCancel != nil {
		d.reconnectCancel()
		d.reconnectCancel = nil
	}
	if isClick(d.Kind) {
		s.cancelClickReplyLocked(d)
		d.clickReady = false
		d.tracker = click.NewTracker()
		d.Info = map[string]any{}
	}
	d.Gen++
	gen := d.Gen
	old := d.conn
	d.conn = nil
	d.control = nil
	d.ControlPoint = false
	d.Closing = false
	d.WantReconnect = false
	// Two slots must never share one link: both would subscribe to the same
	// characteristics and every press would fire twice.
	for _, other := range s.slots {
		if other != d && other.WantReconnect && other.ID == id {
			label := other.Label
			s.mu.Unlock()
			return publicErr("that device is already connected as %s", label)
		}
	}
	d.ID = id
	d.Name = s.names[id]
	d.WantReconnect = true
	d.Attempts = 0
	s.mu.Unlock()

	if old != nil {
		_ = old.Disconnect()
	}
	s.setState(d, StateConnecting, "Connecting…")
	if err := s.openDevice(d, gen); err != nil {
		if s.stale(d, gen) || errors.Is(err, errStale) {
			return nil
		}
		s.mu.Lock()
		d.WantReconnect = false
		s.mu.Unlock()
		s.fail(d, err)
		return err
	}
	return nil
}

// Disconnect closes the slot's link. A connected trainer first gets a
// reset so it is left in a neutral state; that exchange runs in the
// background like ble.js's fire-and-forget reset.
func (s *Session) Disconnect(kind string) {
	s.mu.Lock()
	d := s.slots[kind]
	if d == nil {
		s.mu.Unlock()
		return
	}
	if d.Closing {
		s.mu.Unlock()
		return
	}
	if d.reconnectCancel != nil {
		d.reconnectCancel()
		d.reconnectCancel = nil
	}
	d.WantReconnect = false
	d.Attempts = 0
	if isClick(d.Kind) {
		s.cancelClickReplyLocked(d)
		d.clickReady = false
	}
	resetFirst := d.Kind == "trainer" && d.State == StateOn && d.control != nil
	s.mu.Unlock()

	if resetFirst {
		s.mu.Lock()
		d.Closing = true
		gen := d.Gen
		s.mu.Unlock()
		go func() {
			// The link must stay usable until the reset is answered, so the
			// generation stays current for the indication.
			_ = s.writeControl(ftms.Reset(), "reset")
			s.mu.Lock()
			if gen != d.Gen {
				s.mu.Unlock()
				return
			}
			d.Gen++
			conn := d.conn
			d.conn = nil
			d.control = nil
			d.ControlPoint = false
			d.Closing = false
			s.mu.Unlock()
			if conn != nil {
				_ = conn.Disconnect()
			}
			s.setControl(false, "disconnected")
			s.setState(d, StateOff, "")
		}()
		return
	}

	s.mu.Lock()
	d.Gen++
	conn := d.conn
	d.conn = nil
	d.control = nil
	d.ControlPoint = false
	d.Closing = false
	trainer := d.Kind == "trainer"
	s.mu.Unlock()
	if conn != nil {
		_ = conn.Disconnect()
	}
	// The link is gone: control is no longer held, so the next connect must
	// report it again instead of assuming the old value still holds.
	if trainer {
		s.setControl(false, "disconnected")
	}
	s.setState(d, StateOff, "")
}

// Control runs one control point operation. op is one of request, reset,
// start, pause, stop, setPower, setResistance, setSimulation, spinDown.
func (s *Session) Control(op string, args ControlArgs) error {
	switch op {
	case "request":
		return s.requestControl()
	case "reset":
		return s.writeControl(ftms.Reset(), "reset")
	case "start":
		return s.writeControl(ftms.StartResume(), "start or resume")
	case "pause":
		return s.writeControl(ftms.StopPause(ftms.Pause), "pause")
	case "stop":
		return s.writeControl(ftms.StopPause(ftms.Stop), "stop")
	case "setPower":
		return s.writeControl(ftms.SetTargetPower(args.Watts),
			fmt.Sprintf("target power %d W", int(math.Round(args.Watts))))
	case "setResistance":
		return s.writeControl(ftms.SetTargetResistance(args.Level),
			fmt.Sprintf("target resistance %.1f", args.Level))
	case "setSimulation":
		return s.writeControl(ftms.SetSimulationParameters(args.WindSpeed, args.Grade, args.Crr, args.Cw),
			fmt.Sprintf("simulation: grade %.1f %%, crr %.4f, cw %.2f", args.Grade, args.Crr, args.Cw))
	case "spinDown":
		label := "spin down"
		if args.Cancel {
			label = "cancel spin down"
		}
		return s.writeControl(ftms.SpinDown(args.Cancel), label)
	}
	return publicErr("unknown control op %q", op)
}

// ControlArgs carries the parameters of the Control operations.
type ControlArgs struct {
	Watts     float64 `json:"watts"`
	Level     float64 `json:"level"`
	WindSpeed float64 `json:"windSpeed"`
	Grade     float64 `json:"grade"`
	Crr       float64 `json:"crr"`
	Cw        float64 `json:"cw"`
	Cancel    bool    `json:"cancel"`
}

// --- state helpers --------------------------------------------------------

func isClick(kind string) bool {
	return kind == "click" || kind == "click-2"
}

// stale reports whether the slot's generation moved on; callers hold no lock.
func (s *Session) stale(d *Slot, gen int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return gen != d.Gen
}

// current is the withGen guard of ble.js for notification handlers.
func (s *Session) current(d *Slot, gen int) bool {
	return !s.stale(d, gen)
}

func orConnected(name string) string {
	if name == "" {
		return "Connected"
	}
	return name
}

// deviceEventLocked builds the slot snapshot; s.mu must be held. Info and
// Ranges are cloned: emitted events are marshaled by the SSE handler
// without s.mu, and clickStateHandler mutates d.Info in place, so sharing
// the maps would race (concurrent map read/write).
func (s *Session) deviceEventLocked(d *Slot) DeviceEvent {
	return DeviceEvent{
		Kind:         d.Kind,
		State:        d.State,
		Name:         d.Name,
		Detail:       d.Detail,
		Error:        d.Error,
		Info:         maps.Clone(d.Info),
		Features:     d.Features,
		Ranges:       maps.Clone(d.Ranges),
		ControlPoint: d.ControlPoint,
		ClickVersion: d.clickVersion,
	}
}

func (s *Session) emitDevice(d *Slot) {
	s.mu.Lock()
	evt := s.deviceEventLocked(d)
	s.mu.Unlock()
	s.emit.emit(Event{Type: "device", Data: evt})
}

func (s *Session) setState(d *Slot, state, detail string) {
	s.mu.Lock()
	d.State = state
	d.Detail = detail
	if state != StateError {
		d.Error = ""
	}
	s.mu.Unlock()
	s.trace("state", "", nil, d.Kind+" "+state)
	s.emitDevice(d)
}

func (s *Session) setControl(value bool, reason string) {
	s.mu.Lock()
	if s.hasControl == value {
		s.mu.Unlock()
		return
	}
	s.hasControl = value
	s.mu.Unlock()
	held := "control lost"
	if value {
		held = "control held"
	}
	s.trace("control", "", nil, held+": "+reason)
	s.emit.emit(Event{Type: "control", Data: ControlEvent{HasControl: value, Reason: reason}})
}

// fail puts the slot into the error state with the error's message. Only a
// PublicError's text reaches the device event; a transport error is traced
// in full and the slot reports a fixed message, so the D-Bus text never
// travels on the event stream to the page.
func (s *Session) fail(d *Slot, err error) {
	message := "The device could not be connected."
	var pe *PublicError
	if errors.As(err, &pe) {
		message = pe.Error()
	}
	s.mu.Lock()
	d.Error = message
	s.mu.Unlock()
	s.trace("error", "", nil, d.Kind+": "+err.Error())
	s.setState(d, StateError, message)
}

// trace emits one log event. The browser client feeds the debug log with
// every event and notifies its log listeners only for control traffic, the
// same split ble.js makes between trace() and log().
func (s *Session) trace(kind, dir string, value []byte, text string) {
	s.emit.emit(Event{Type: "log", Data: LogEvent{
		Kind: kind,
		Dir:  dir,
		Hex:  ftms.Hex(value, 0),
		Text: text,
		At:   nowMs(),
	}})
}

// --- connection attempts --------------------------------------------------

// connect opens the link, stores it on the slot and starts the drop watcher.
func (s *Session) connect(d *Slot, gen int) (blelink.Conn, error) {
	s.mu.Lock()
	id := d.ID
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(s.ctx, s.ConnectTimeout)
	defer cancel()
	conn, err := s.central.Connect(ctx, id)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	if gen != d.Gen {
		s.mu.Unlock()
		_ = conn.Disconnect()
		return nil, errStale
	}
	d.conn = conn
	s.mu.Unlock()
	go s.watchDrop(d, gen, conn)
	s.trace("connect", "", nil, "gatt connected")
	return conn, nil
}

// watchDrop turns a closed Done channel into the disconnect handling.
func (s *Session) watchDrop(d *Slot, gen int, conn blelink.Conn) {
	<-conn.Done()
	s.onDisconnected(d, gen, conn)
}

// onDisconnected ports ble.js's gattserverdisconnected handler.
func (s *Session) onDisconnected(d *Slot, gen int, conn blelink.Conn) {
	s.mu.Lock()
	if gen != d.Gen || d.conn != conn {
		s.mu.Unlock()
		return
	}
	d.Gen++
	if d.reconnectCancel != nil {
		d.reconnectCancel()
		d.reconnectCancel = nil
	}
	trainer := d.Kind == "trainer"
	if trainer {
		s.cancelExchangeLocked("disconnected")
	}
	if isClick(d.Kind) {
		s.cancelClickReplyLocked(d)
		d.clickReady = false
	}
	d.conn = nil
	d.control = nil
	d.ControlPoint = false
	d.Closing = false
	wantReconnect := d.WantReconnect && d.ID != ""
	kind := d.Kind
	s.mu.Unlock()

	s.trace("state", "", nil, "link dropped: "+kind)
	if trainer {
		s.setControl(false, "disconnected")
	}
	if !wantReconnect {
		s.setState(d, StateOff, "")
		return
	}
	if isClick(kind) {
		s.setState(d, StateSleeping, "Asleep — press a button to wake")
	} else {
		s.setState(d, StateError, "Connection lost, reconnecting…")
	}
	s.scheduleReconnect(d)
}

// scheduleReconnect ports ble.js's backoff: 2, 4, 8, 16 s and then every
// 30 s, for as long as the rider wants the device.
func (s *Session) scheduleReconnect(d *Slot) {
	s.mu.Lock()
	if !d.WantReconnect || d.ID == "" {
		s.mu.Unlock()
		return
	}
	if d.State == StateConnecting || d.State == StateOn || d.conn != nil {
		s.mu.Unlock()
		return
	}
	delay := s.ReconnectDelays[min(d.Attempts, len(s.ReconnectDelays)-1)]
	d.Attempts++
	gen := d.Gen
	attempts := d.Attempts
	kind := d.Kind
	if d.reconnectCancel != nil {
		d.reconnectCancel()
	}
	ctx, cancel := context.WithCancel(s.ctx)
	d.reconnectCancel = cancel
	s.mu.Unlock()

	if attempts == len(s.ReconnectDelays)+1 && !isClick(kind) {
		s.trace("state", "", nil, "reconnect continuing at the last delay")
		s.setState(d, StateError, fmt.Sprintf("Connection lost, retrying every %d s.", int(delay.Seconds())))
	}
	s.trace("state", "", nil, fmt.Sprintf("reconnect scheduled: attempt %d in %s", attempts, delay))

	go func() {
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		if s.stale(d, gen) {
			return
		}
		s.mu.Lock()
		if !d.WantReconnect || d.ID == "" || d.State == StateConnecting || d.State == StateOn {
			s.mu.Unlock()
			return
		}
		s.mu.Unlock()
		if err := s.openDevice(d, gen); err == nil {
			return
		} else if s.stale(d, gen) || errors.Is(err, errStale) {
			return
		} else if errors.Is(err, blelink.ErrNotFound) {
			// A missing service or characteristic will not fix itself;
			// retrying forever only hides the real error.
			s.mu.Lock()
			d.WantReconnect = false
			s.mu.Unlock()
			s.fail(d, err)
			return
		} else {
			s.trace("error", "", nil, "reconnect attempt failed: "+err.Error())
		}
		// The attempt failed; say so before scheduling the next one. A
		// sleeping Click stays quiet instead of turning into an error chip.
		s.mu.Lock()
		wantReconnect := d.WantReconnect && d.ID != ""
		s.mu.Unlock()
		if !wantReconnect {
			return
		}
		if isClick(kind) {
			s.setState(d, StateSleeping, "Asleep — press a button to wake")
		} else {
			s.setState(d, StateError, "Connection lost, retrying…")
		}
		s.scheduleReconnect(d)
	}()
}

// openDevice dispatches to the slot kind's setup sequence.
func (s *Session) openDevice(d *Slot, gen int) error {
	switch d.Kind {
	case "trainer":
		return s.openTrainer(d, gen)
	case "hr":
		return s.openSensor(d, gen, hrService, charUUID(ftms.CharHeartRateMeasurement), "heart rate measurement", s.hrHandler)
	case "csc":
		return s.openSensor(d, gen, cscService, charUUID(ftms.CharCSCMeasurement), "csc measurement", s.cscHandler)
	case "power":
		return s.openSensor(d, gen, powerService, charUUID(ftms.CharPowerMeasurement), "cycling power measurement", s.powerHandler)
	default:
		return s.openClick(d, gen)
	}
}

// readOptional reads a characteristic, tracing and swallowing the error like
// ble.js's optional() helper.
func (s *Session) readOptional(conn blelink.Conn, service, char, label string) []byte {
	ch, err := conn.Char(service, char)
	if err != nil {
		s.trace("optional", "", nil, label+" failed: "+err.Error())
		return nil
	}
	value, err := ch.Read()
	if err != nil {
		s.trace("optional", "", nil, label+" failed: "+err.Error())
		return nil
	}
	s.trace("read", "rx", value, label)
	return value
}

// readText reads a string characteristic, stripping trailing NULs.
func (s *Session) readText(conn blelink.Conn, service, char, label string) string {
	value := s.readOptional(conn, service, char, label)
	if value == nil {
		return ""
	}
	return strings.TrimSpace(strings.TrimRight(string(value), "\x00"))
}

// openTrainer ports ble.js's openTrainer: feature and range reads, the
// subscriptions, the optional control point and the device info, then the
// Request Control exchange.
func (s *Session) openTrainer(d *Slot, gen int) error {
	s.setState(d, StateConnecting, "Connecting…")
	conn, err := s.connect(d, gen)
	if err != nil {
		return err
	}
	fail := func(err error) error {
		// Drop the slot's reference before disconnecting, so the drop
		// watcher ignores this teardown (its d.conn != conn guard) instead
		// of bumping the generation under the caller's feet — ble.js
		// detaches its disconnect listener the same way before failing.
		s.mu.Lock()
		if d.conn == conn {
			d.conn = nil
		}
		s.mu.Unlock()
		_ = conn.Disconnect()
		return err
	}

	var features *ftms.Features
	if v := s.readOptional(conn, ftmsService, charUUID(ftms.CharFeature), "fitness machine feature"); v != nil {
		features = ftms.ParseFeatures(v)
	}
	ranges := map[string]any{"inclination": nil, "power": nil, "speed": nil, "resistance": nil}
	if v := s.readOptional(conn, ftmsService, charUUID(ftms.CharInclinationRange), "inclination range"); v != nil {
		ranges["inclination"] = ftms.ParseInclinationRange(v)
	}
	if v := s.readOptional(conn, ftmsService, charUUID(ftms.CharPowerRange), "power range"); v != nil {
		ranges["power"] = ftms.ParsePowerRange(v)
	}
	if v := s.readOptional(conn, ftmsService, charUUID(ftms.CharSpeedRange), "speed range"); v != nil {
		ranges["speed"] = ftms.ParseSpeedRange(v)
	}
	if v := s.readOptional(conn, ftmsService, charUUID(ftms.CharResistanceRange), "resistance range"); v != nil {
		ranges["resistance"] = ftms.ParseResistanceRange(v)
	}
	if s.stale(d, gen) {
		return fail(errStale)
	}

	// Indoor bike data is required; status and training status are optional.
	bike, err := conn.Char(ftmsService, charUUID(ftms.CharIndoorBikeData))
	if err != nil {
		return fail(err)
	}
	if err := bike.Subscribe(s.bikeHandler(d, gen)); err != nil {
		return fail(err)
	}
	s.trace("subscribe", "", nil, "indoor bike data notifications on")
	if st, err := conn.Char(ftmsService, charUUID(ftms.CharStatus)); err == nil {
		if err := st.Subscribe(s.statusHandler(d, gen)); err == nil {
			s.trace("subscribe", "", nil, "fitness machine status notifications on")
		} else {
			s.trace("subscribe", "", nil, "fitness machine status failed: "+err.Error())
		}
	}
	if ts, err := conn.Char(ftmsService, charUUID(ftms.CharTrainingStatus)); err == nil {
		if err := ts.Subscribe(s.trainingHandler(d, gen)); err == nil {
			s.trace("subscribe", "", nil, "training status notifications on")
		} else {
			s.trace("subscribe", "", nil, "training status failed: "+err.Error())
		}
	}

	// The control point is optional; a trainer without it cannot be ridden
	// in ERG or simulation mode, and the capabilities say so.
	var control blelink.Char
	if cp, err := conn.Char(ftmsService, charUUID(ftms.CharControlPoint)); err == nil {
		if err := cp.Subscribe(s.controlHandler(d, gen)); err == nil {
			control = cp
			s.trace("subscribe", "", nil, "control point notifications on")
		} else {
			s.trace("subscribe", "", nil, "control point failed: "+err.Error())
		}
	}

	info := map[string]any{
		"manufacturer": s.readText(conn, deviceInfoService, charUUID(ftms.CharManufacturerName), "manufacturer name"),
		"model":        s.readText(conn, deviceInfoService, charUUID(ftms.CharModelNumber), "model number"),
		"firmware":     s.readText(conn, deviceInfoService, charUUID(ftms.CharFirmwareRevision), "firmware revision"),
	}

	s.mu.Lock()
	if gen != d.Gen {
		s.mu.Unlock()
		return fail(errStale)
	}
	s.lastCSC = nil
	d.control = control
	d.ControlPoint = control != nil
	d.Features = features
	d.Ranges = ranges
	d.Info = info
	d.Attempts = 0
	name := d.Name
	s.mu.Unlock()

	s.setState(d, StateOn, orConnected(name))
	if control != nil {
		if err := s.requestControl(); err != nil && !errors.Is(err, errStale) {
			s.trace("control", "", nil, "request control failed: "+err.Error())
			s.setControl(false, err.Error())
		}
	} else {
		s.setControl(false, "no control point")
	}
	return nil
}

// openSensor ports the heart rate, cadence and power meter setups: one
// required measurement subscription and an optional battery read.
func (s *Session) openSensor(d *Slot, gen int, service, char, label string, handler func(*Slot, int) func([]byte)) error {
	s.setState(d, StateConnecting, "Connecting…")
	conn, err := s.connect(d, gen)
	if err != nil {
		return err
	}
	fail := func(err error) error {
		// See openTrainer: drop the slot's reference first so the drop
		// watcher ignores this teardown.
		s.mu.Lock()
		if d.conn == conn {
			d.conn = nil
		}
		s.mu.Unlock()
		_ = conn.Disconnect()
		return err
	}
	ch, err := conn.Char(service, char)
	if err != nil {
		return fail(err)
	}
	if err := ch.Subscribe(handler(d, gen)); err != nil {
		return fail(err)
	}
	s.trace("subscribe", "", nil, label+" notifications on")
	info := map[string]any{}
	if v := s.readOptional(conn, batteryService, charUUID(ftms.CharBatteryLevel), "battery level"); len(v) >= 1 {
		info["battery"] = int(v[0])
	}

	s.mu.Lock()
	if gen != d.Gen {
		s.mu.Unlock()
		return fail(errStale)
	}
	if d.Kind == "csc" {
		s.lastCSC = nil
	}
	d.Info = info
	d.Attempts = 0
	name := d.Name
	s.mu.Unlock()
	s.setState(d, StateOn, orConnected(name))
	return nil
}

// openClick ports ble.js's openClick: the primary or fallback service, the
// state and sync subscriptions, the RideOn handshake with its reply timeout
// and the v2 finalize write.
func (s *Session) openClick(d *Slot, gen int) error {
	s.mu.Lock()
	quiet := d.State == StateSleeping
	s.mu.Unlock()
	if !quiet {
		s.setState(d, StateConnecting, "Connecting…")
	}
	conn, err := s.connect(d, gen)
	if err != nil {
		return err
	}
	fail := func(err error) error {
		s.mu.Lock()
		d.clickReady = false
		s.cancelClickReplyLocked(d)
		if d.conn == conn {
			d.conn = nil
		}
		s.mu.Unlock()
		_ = conn.Disconnect()
		return err
	}

	service := click.ServicePrimary
	if _, err := conn.Char(service, click.CharAsync); err != nil {
		s.trace("connect", "", nil, "click primary service unavailable: "+err.Error())
		service = click.ServiceFallback
	}
	asyncCh, err := conn.Char(service, click.CharAsync)
	if err != nil {
		return fail(err)
	}
	if err := asyncCh.Subscribe(s.clickStateHandler(d, gen)); err != nil {
		return fail(err)
	}
	syncTx, err := conn.Char(service, click.CharSyncTX)
	if err != nil {
		return fail(err)
	}
	if err := syncTx.Subscribe(s.clickSyncHandler(d, gen)); err != nil {
		return fail(err)
	}
	syncRx, err := conn.Char(service, click.CharSyncRX)
	if err != nil {
		return fail(err)
	}
	if s.stale(d, gen) {
		return fail(errStale)
	}

	// Handshake: write RideOn and wait for the reply on SYNC_TX.
	reply := make(chan string, 1)
	s.mu.Lock()
	d.clickReply = reply
	s.mu.Unlock()
	s.trace("click", "tx", click.RideOn, "handshake RideOn")
	if err := syncRx.WriteCommand(click.RideOn); err != nil {
		return fail(err)
	}
	var version string
	select {
	case version = <-reply:
	case <-time.After(s.ResponseTimeout):
		s.trace("click", "", nil, "handshake reply timed out after "+s.ResponseTimeout.String())
	}
	s.mu.Lock()
	if d.clickReply == reply {
		d.clickReply = nil
	}
	stale := gen != d.Gen
	s.mu.Unlock()
	if stale {
		return fail(errStale)
	}
	if version == "" {
		return fail(publicErr("no answer from the Zwift Click; press a button and try again"))
	}
	s.trace("click", "", nil, "handshake complete: "+version)
	if version == "v2" {
		s.trace("click", "tx", click.V2Finalize, "handshake v2 finalize")
		if err := syncRx.WriteCommand(click.V2Finalize); err != nil {
			return fail(err)
		}
	}

	s.mu.Lock()
	info := map[string]any{}
	for k, v := range d.Info {
		info[k] = v
	}
	s.mu.Unlock()
	if v := s.readOptional(conn, batteryService, charUUID(ftms.CharBatteryLevel), "battery level"); len(v) >= 1 {
		info["battery"] = int(v[0])
	}

	s.mu.Lock()
	if gen != d.Gen {
		s.mu.Unlock()
		return fail(errStale)
	}
	if d.tracker == nil {
		d.tracker = click.NewTracker()
	}
	d.Info = info
	d.clickVersion = version
	d.clickReady = true
	d.Attempts = 0
	name := d.Name
	s.mu.Unlock()
	s.setState(d, StateOn, orConnected(name))
	return nil
}

// cancelClickReplyLocked resolves a pending handshake waiter with no
// answer; s.mu must be held.
func (s *Session) cancelClickReplyLocked(d *Slot) {
	if d.clickReply == nil {
		return
	}
	ch := d.clickReply
	d.clickReply = nil
	select {
	case ch <- "":
	default:
	}
}

// --- notification handlers ------------------------------------------------

func (s *Session) bikeHandler(d *Slot, gen int) func([]byte) {
	return func(p []byte) {
		if !s.current(d, gen) {
			return
		}
		data := ftms.ParseIndoorBikeData(p)
		if data == nil {
			s.trace("bike", "rx", p, "indoor bike data: parse failed")
			return
		}
		s.trace("bike", "rx", p, "indoor bike data")
		s.emit.emit(Event{Type: "bike", Data: BikeEvent{Data: data, Raw: ftms.Hex(p, 0), At: nowMs()}})
	}
}

func (s *Session) statusHandler(d *Slot, gen int) func([]byte) {
	return func(p []byte) {
		if !s.current(d, gen) {
			return
		}
		status := ftms.ParseStatus(p)
		if status == nil {
			s.trace("status", "rx", p, "status: parse failed")
			return
		}
		s.trace("status", "rx", p, status.Name)
		s.emit.emit(Event{Type: "status", Data: status})
		if status.Op == 0xff {
			// The trainer took the control back; ask for it again once.
			s.setControl(false, status.Name)
			go func() {
				if err := s.requestControl(); err != nil && !errors.Is(err, errStale) {
					s.trace("control", "", nil, "re-request control failed: "+err.Error())
				}
			}()
		}
	}
}

func (s *Session) trainingHandler(d *Slot, gen int) func([]byte) {
	return func(p []byte) {
		if !s.current(d, gen) {
			return
		}
		status := ftms.ParseTrainingStatus(p)
		if status == nil {
			s.trace("training", "rx", p, "training status: parse failed")
			return
		}
		s.trace("training", "rx", p, status.Name)
		s.emit.emit(Event{Type: "training", Data: status})
	}
}

func (s *Session) hrHandler(d *Slot, gen int) func([]byte) {
	return func(p []byte) {
		if !s.current(d, gen) {
			return
		}
		data := ftms.ParseHeartRate(p)
		if data == nil {
			s.trace("hr", "rx", p, "heart rate: parse failed")
			return
		}
		s.trace("hr", "rx", p, "heart rate")
		s.emit.emit(Event{Type: "hr", Data: HREvent{Data: data, Raw: ftms.Hex(p, 0), At: nowMs()}})
	}
}

func (s *Session) cscHandler(d *Slot, gen int) func([]byte) {
	return func(p []byte) {
		if !s.current(d, gen) {
			return
		}
		data := ftms.ParseCSC(p)
		if data == nil {
			s.trace("csc", "rx", p, "csc: parse failed")
			return
		}
		s.trace("csc", "rx", p, "csc measurement")
		s.mu.Lock()
		cadence, ok := ftms.CrankCadence(s.lastCSC, data)
		s.lastCSC = data
		s.mu.Unlock()
		var cad *float64
		if ok {
			cad = &cadence
		}
		s.emit.emit(Event{Type: "csc", Data: CSCEvent{Data: data, Cadence: cad, At: nowMs()}})
	}
}

func (s *Session) powerHandler(d *Slot, gen int) func([]byte) {
	return func(p []byte) {
		if !s.current(d, gen) {
			return
		}
		data := ftms.ParseCyclingPower(p)
		if data == nil {
			s.trace("power", "rx", p, "cycling power: parse failed")
			return
		}
		s.trace("power", "rx", p, "cycling power")
		s.emit.emit(Event{Type: "power", Data: PowerEvent{Data: data, Power: data.Power, Raw: ftms.Hex(p, 0), At: nowMs()}})
	}
}

func (s *Session) clickStateHandler(d *Slot, gen int) func([]byte) {
	return func(p []byte) {
		if !s.current(d, gen) {
			return
		}
		s.trace("click", "rx", p, "click notification")
		if level, ok := click.ParseBattery(p); ok {
			s.mu.Lock()
			changed := d.Info["battery"] != level
			if changed {
				d.Info["battery"] = level
			}
			s.mu.Unlock()
			if changed {
				s.emitDevice(d)
			}
			return
		}
		s.mu.Lock()
		ready := d.clickReady
		tracker := d.tracker
		var presses []string
		if ready && tracker != nil {
			presses = tracker.Update(p)
		}
		s.mu.Unlock()
		if !ready || tracker == nil {
			return
		}
		for _, button := range presses {
			s.trace("click", "", nil, "button pressed: "+button)
			s.emit.emit(Event{Type: "click", Data: ClickEvent{Button: button, Slot: d.Kind, At: nowMs()}})
		}
	}
}

func (s *Session) clickSyncHandler(d *Slot, gen int) func([]byte) {
	return func(p []byte) {
		if !s.current(d, gen) {
			return
		}
		s.trace("click", "rx", p, "click sync reply")
		version := click.ParseHandshakeReply(p)
		if version == "" {
			return
		}
		s.mu.Lock()
		ch := d.clickReply
		if ch != nil {
			d.clickReply = nil
		}
		s.mu.Unlock()
		if ch == nil {
			s.trace("click", "", nil, "click handshake reply had no waiter: "+version)
			return
		}
		ch <- version
	}
}
