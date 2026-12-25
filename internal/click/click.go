// Package click implements the Zwift Click protocol helpers: frame parsing,
// the RideOn handshake and the press tracker.
//
// The Click v1 reports ClickKeyPadStatus (0x37: field 1 plus, field 2 minus,
// 0 pressed). The Click v2 reports RideKeyPadStatus (0x23: field 1
// ButtonMap, active-low; plus 0x1000, minus 0x100). Both repeat their full
// state several times a second, so presses are derived from state changes
// rather than notifications.
//
// It is a Go port of web/static/js/click.js. The browser keeps its own copy
// for Web Bluetooth mode, so the two must stay in agreement; the tests run
// the same recorded-byte fixtures against both implementations.
package click

// GATT service and characteristic UUIDs of the Click.
const (
	ServicePrimary  = "0000fc82-0000-1000-8000-00805f9b34fb"
	ServiceFallback = "00000001-19ca-4651-86e5-fa29dcdd09d1"

	CharAsync  = "00000002-19ca-4651-86e5-fa29dcdd09d1"
	CharSyncRX = "00000003-19ca-4651-86e5-fa29dcdd09d1"
	CharSyncTX = "00000004-19ca-4651-86e5-fa29dcdd09d1"
)

// Frame types.
const (
	FrameClickV1 = 0x37
	FrameRide    = 0x23
	FrameBattery = 0x19
)

// ButtonMap bits of the Click v2, active-low.
const (
	ButtonPlus  = 0x1000
	ButtonMinus = 0x100
)

// RideOn is the handshake write that asks the Click to talk to this host.
var RideOn = []byte{0x52, 0x69, 0x64, 0x65, 0x4f, 0x6e}

// V2Finalize is written after the handshake reply on a Click v2.
var V2Finalize = []byte{0xff, 0x04, 0x00}

// Snapshot is one decoded button state. Version is "v1" or "v2".
type Snapshot struct {
	Version string `json:"version"`
	Plus    bool   `json:"plus"`
	Minus   bool   `json:"minus"`
}

// readVarint reads a protobuf varint at pos, returning the value, the next
// position and whether the read succeeded.
func readVarint(bytes []byte, pos int) (uint64, int, bool) {
	var value uint64
	scale := uint64(1)
	for i := 0; i < 5; i++ {
		if pos >= len(bytes) {
			return 0, 0, false
		}
		b := bytes[pos]
		pos++
		value += uint64(b&0x7f) * scale
		if b&0x80 == 0 {
			return value, pos, true
		}
		scale *= 128
	}
	return 0, 0, false
}

// fields walks the protobuf fields from start and hands each varint to
// onVarint. It returns false for any field that leaves the packet or uses an
// unknown wire type.
func fields(bytes []byte, start int, onVarint func(field, value uint64)) bool {
	pos := start
	for pos < len(bytes) {
		tag, next, ok := readVarint(bytes, pos)
		if !ok {
			return false
		}
		pos = next
		field := tag / 8
		wire := tag % 8
		switch wire {
		case 0:
			val, next, ok := readVarint(bytes, pos)
			if !ok {
				return false
			}
			pos = next
			if field > 0 {
				onVarint(field, val)
			}
		case 1:
			pos += 8
		case 2:
			length, next, ok := readVarint(bytes, pos)
			if !ok || length > uint64(len(bytes)) {
				return false
			}
			pos = next + int(length) //nolint:gosec // Guarded by the length check above.
		case 5:
			pos += 4
		default:
			return false
		}
		if pos > len(bytes) {
			return false
		}
	}
	return true
}

// Parse decodes one Click frame into a button snapshot, or returns nil for
// unknown, empty and malformed frames.
func Parse(input []byte) *Snapshot {
	if len(input) < 1 {
		return nil
	}
	switch input[0] {
	case FrameClickV1:
		return parseV1(input)
	case FrameRide:
		return parseRide(input)
	}
	return nil
}

func parseV1(bytes []byte) *Snapshot {
	// Protobuf default for the enum is ON (0), so an omitted field is pressed.
	state := map[uint64]uint64{1: 0, 2: 0}
	ok := fields(bytes, 1, func(field, value uint64) {
		if field == 1 || field == 2 {
			state[field] = value
		}
	})
	if !ok {
		return nil
	}
	return &Snapshot{
		Version: "v1",
		Plus:    state[1] == 0,
		Minus:   state[2] == 0,
	}
}

func parseRide(bytes []byte) *Snapshot {
	var buttonMap uint64
	seen := false
	ok := fields(bytes, 1, func(field, value uint64) {
		if field == 1 && !seen {
			buttonMap = value
			seen = true
		}
	})
	if !ok || !seen {
		return nil
	}
	return &Snapshot{
		Version: "v2",
		Plus:    buttonMap&ButtonPlus == 0,
		Minus:   buttonMap&ButtonMinus == 0,
	}
}

// ParseBattery reads the battery level from a 0x19 notification (field 2,
// percent). The second return value is false when the notification carries
// no valid level.
func ParseBattery(input []byte) (int, bool) {
	if len(input) < 1 || input[0] != FrameBattery {
		return 0, false
	}
	level := -1
	ok := fields(input, 1, func(field, value uint64) {
		if field == 2 && value <= 100 {
			level = int(value)
		}
	})
	if !ok || level < 0 {
		return 0, false
	}
	return level, true
}

// ParseHandshakeReply identifies the Click generation from a RideOn reply:
// the ASCII "RideOn", a major version byte and 0x03. It returns "v1", "v2"
// or "" when the reply is not a handshake answer.
func ParseHandshakeReply(input []byte) string {
	if len(input) < len(RideOn)+2 {
		return ""
	}
	for i, b := range RideOn {
		if input[i] != b {
			return ""
		}
	}
	major := input[len(RideOn)]
	minor := input[len(RideOn)+1]
	if minor != 0x03 {
		return ""
	}
	switch major {
	case 0x01:
		return "v1"
	case 0x02:
		return "v2"
	}
	return ""
}

// Tracker derives one press per released -> pressed edge from the repeated
// state snapshots. The first snapshot is compared with the released state,
// so a press that wakes the device is delivered. Keeping the tracker across
// an automatic reconnect suppresses a button that is still held from firing
// again; a fresh manual connection resets it.
type Tracker struct {
	last *Snapshot
}

// NewTracker returns a fresh press tracker.
func NewTracker() *Tracker {
	return &Tracker{}
}

// Update feeds one frame and returns the buttons pressed since the last
// snapshot ("plus", "minus", or both).
func (t *Tracker) Update(input []byte) []string {
	snapshot := Parse(input)
	if snapshot == nil {
		return nil
	}
	var presses []string
	if (t.last == nil || !t.last.Plus) && snapshot.Plus {
		presses = append(presses, "plus")
	}
	if (t.last == nil || !t.last.Minus) && snapshot.Minus {
		presses = append(presses, "minus")
	}
	t.last = snapshot
	return presses
}

// Reset returns the tracker to a fresh released baseline.
func (t *Tracker) Reset() {
	t.last = nil
}
