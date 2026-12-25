package click

import (
	"reflect"
	"testing"
)

// The fixtures mirror web/static/js/click.test.js so the Go port and the
// browser implementation are checked against the same recorded bytes.

var (
	v1Idle  = []byte{0x37, 0x08, 0x01, 0x10, 0x01}
	v1Plus  = []byte{0x37, 0x08, 0x00, 0x10, 0x01}
	v1Minus = []byte{0x37, 0x08, 0x01, 0x10, 0x00}
	v1Both  = []byte{0x37, 0x08, 0x00, 0x10, 0x00}
	v2Idle  = []byte{0x23, 0x08, 0xff, 0xff, 0xff, 0xff, 0x0f}
	v2Plus  = []byte{0x23, 0x08, 0xff, 0xdf, 0xff, 0xff, 0x0f}
	v2Minus = []byte{0x23, 0x08, 0xff, 0xfd, 0xff, 0xff, 0x0f}
	v2Both  = []byte{0x23, 0x08, 0xff, 0xdd, 0xff, 0xff, 0x0f}
)

func TestV1FramesDecodePlusAndMinusByField(t *testing.T) {
	cases := []struct {
		frame []byte
		want  *Snapshot
	}{
		{v1Idle, &Snapshot{Version: "v1", Plus: false, Minus: false}},
		{v1Plus, &Snapshot{Version: "v1", Plus: true, Minus: false}},
		{v1Minus, &Snapshot{Version: "v1", Plus: false, Minus: true}},
		{v1Both, &Snapshot{Version: "v1", Plus: true, Minus: true}},
	}
	for _, c := range cases {
		if got := Parse(c.frame); !reflect.DeepEqual(got, c.want) {
			t.Errorf("Parse(% x) = %+v, want %+v", c.frame, got, c.want)
		}
	}
}

func TestV1OmittedFieldsFollowProtobufDefault(t *testing.T) {
	cases := []struct {
		frame []byte
		want  *Snapshot
	}{
		{[]byte{0x37, 0x08, 0x01}, &Snapshot{Version: "v1", Plus: false, Minus: true}},
		{[]byte{0x37, 0x10, 0x01}, &Snapshot{Version: "v1", Plus: true, Minus: false}},
	}
	for _, c := range cases {
		if got := Parse(c.frame); !reflect.DeepEqual(got, c.want) {
			t.Errorf("Parse(% x) = %+v, want %+v", c.frame, got, c.want)
		}
	}
}

func TestV2VarintBitmaskActiveLow(t *testing.T) {
	cases := []struct {
		frame []byte
		want  *Snapshot
	}{
		{v2Idle, &Snapshot{Version: "v2", Plus: false, Minus: false}},
		{v2Plus, &Snapshot{Version: "v2", Plus: true, Minus: false}},
		{v2Minus, &Snapshot{Version: "v2", Plus: false, Minus: true}},
		{v2Both, &Snapshot{Version: "v2", Plus: true, Minus: true}},
	}
	for _, c := range cases {
		if got := Parse(c.frame); !reflect.DeepEqual(got, c.want) {
			t.Errorf("Parse(% x) = %+v, want %+v", c.frame, got, c.want)
		}
	}
}

func TestUnknownEmptyAndMalformedFrames(t *testing.T) {
	frames := [][]byte{
		{0x15},
		{0x19, 0x10, 0x64},
		{0x23},             // v2 without ButtonMap
		{0x23, 0x08, 0xff}, // truncated varint
		{0x37, 0x08, 0x80}, // truncated v1 varint
		{0x07, 0x08},       // Play frames are not clicks
		{},
	}
	for _, frame := range frames {
		if got := Parse(frame); got != nil {
			t.Errorf("Parse(% x) = %+v, want nil", frame, got)
		}
	}
	if Parse(nil) != nil {
		t.Error("Parse(nil) != nil")
	}
}

func TestBatteryNotificationReadsField2(t *testing.T) {
	cases := []struct {
		frame []byte
		want  int
		ok    bool
	}{
		{[]byte{0x19, 0x10, 0x64}, 100, true},
		{[]byte{0x19, 0x10, 0x2a}, 42, true},
		{[]byte{0x19, 0x10, 0x65}, 0, false}, // over 100 percent
		{[]byte{0x19, 0x08, 0x64}, 0, false}, // field 1 is not the Click v2 level
		{[]byte{0x23, 0x08, 0xff}, 0, false},
	}
	for _, c := range cases {
		got, ok := ParseBattery(c.frame)
		if ok != c.ok || (ok && got != c.want) {
			t.Errorf("ParseBattery(% x) = %d, %v; want %d, %v", c.frame, got, ok, c.want, c.ok)
		}
	}
}

func TestHandshakeRepliesIdentifyV1AndV2(t *testing.T) {
	reply := func(tail ...byte) []byte {
		return append(append([]byte{}, RideOn...), tail...)
	}
	if got := ParseHandshakeReply(reply(0x01, 0x03)); got != "v1" {
		t.Errorf("reply = %q, want v1", got)
	}
	if got := ParseHandshakeReply(reply(0x02, 0x03)); got != "v2" {
		t.Errorf("reply = %q, want v2", got)
	}
	bad := [][]byte{
		reply(0x01, 0x04), // Play reply
		reply(0x03, 0x03),
		append([]byte{}, RideOn...), // short reply
		{0x00, 0x69, 0x64, 0x65, 0x4f, 0x6e, 0x01, 0x03},
	}
	for _, frame := range bad {
		if got := ParseHandshakeReply(frame); got != "" {
			t.Errorf("ParseHandshakeReply(% x) = %q, want \"\"", frame, got)
		}
	}
}

func TestRepeatedSnapshotsProduceOnePressPerEdge(t *testing.T) {
	tracker := NewTracker()
	steps := []struct {
		frame []byte
		want  []string
	}{
		{v1Plus, []string{"plus"}},   // first pressed frame is a press
		{v1Plus, nil},                // held repeat
		{v1Plus, nil},                // held repeat
		{v1Idle, nil},                // release
		{v1Plus, []string{"plus"}},   // pressed again
		{v1Minus, []string{"minus"}}, // plus released, minus pressed
		{v1Idle, nil},
		{v1Both, []string{"plus", "minus"}},
		{v2Plus, nil}, // v2 plus is still held, minus released
		{v2Idle, nil},
		{v2Plus, []string{"plus"}},
	}
	for i, s := range steps {
		if got := tracker.Update(s.frame); !reflect.DeepEqual(got, s.want) {
			t.Errorf("step %d: Update(% x) = %v, want %v", i, s.frame, got, s.want)
		}
	}
}

func TestLeftPuckRelayingRightButtonMapDeduplicates(t *testing.T) {
	tracker := NewTracker()
	tracker.Update(v2Idle)
	if got := tracker.Update(v2Plus); !reflect.DeepEqual(got, []string{"plus"}) {
		t.Errorf("first press = %v", got)
	}
	if got := tracker.Update(v2Plus); len(got) != 0 {
		t.Errorf("relayed frame = %v, want no press", got)
	}
}

func TestResetStartsFromFreshReleasedBaseline(t *testing.T) {
	tracker := NewTracker()
	tracker.Update(v1Plus)
	tracker.Reset()
	if got := tracker.Update(v1Plus); !reflect.DeepEqual(got, []string{"plus"}) {
		t.Errorf("press after reset = %v", got)
	}
}
