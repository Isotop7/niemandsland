package fit

import (
	"bytes"
	"math"
	"testing"

	"niemandsland/internal/fittest"
)

func TestCRCMatchesBitwiseDefinition(t *testing.T) {
	inputs := [][]byte{
		nil,
		{0x00},
		{0xFF},
		{0x0E, 0x10, 0x2D, 0x08, 0x78, 0x56, 0x34, 0x12, 0x2E, 0x46, 0x49, 0x54},
		[]byte(".FIT"),
	}
	for i := 0; i < 200; i++ {
		in := make([]byte, i)
		for j := range in {
			in[j] = byte(i*31 + j*17) //nolint:gosec // Test data needs arbitrary byte values.
		}
		inputs = append(inputs, in)
	}
	for _, in := range inputs {
		if got, want := CRC(in), fittest.CRC(in); got != want {
			t.Fatalf("CRC(%x) = %#04x, bitwise gives %#04x", in, got, want)
		}
	}
}

func ptr[T any](v T) *T { return &v }

func TestTimestamp(t *testing.T) {
	if got := Timestamp(EpochUnix); got != 0 {
		t.Errorf("epoch maps to %d, want 0", got)
	}
	if got := Timestamp(EpochUnix + 1234); got != 1234 {
		t.Errorf("got %d, want 1234", got)
	}
	if got := Timestamp(0); got != 0 {
		t.Errorf("pre-epoch time should clamp to 0, got %d", got)
	}
}

func TestEncodeActivityRoundTrip(t *testing.T) {
	e := New()
	start := int64(1765560000) // 2025-12-12T17:20:00Z
	e.WriteFileID(FileID{Type: FileActivity, Manufacturer: ManufacturerDevelopment, Product: 1, Serial: 42, TimeCreated: Timestamp(start)})
	e.WriteEvent(Event{Timestamp: Timestamp(start), Event: EventTimer, EventType: EventTypeStart})

	lat, lon, alt := 49.41461, 8.681495, 114.3
	speed, dist, grade := 8.333, 1234.5, -3.25
	e.WriteRecord(Record{
		Timestamp: Timestamp(start + 1),
		Lat:       &lat, Lon: &lon, Altitude: &alt,
		HeartRate: ptr(uint8(142)), Cadence: ptr(uint8(88)),
		Distance: &dist, Speed: &speed, Power: ptr(uint16(215)), Grade: &grade,
	})
	// Second record without position, speed or grade: fields must be invalid.
	e.WriteRecord(Record{
		Timestamp: Timestamp(start + 2),
		HeartRate: ptr(uint8(143)), Cadence: ptr(uint8(89)),
		Distance: ptr(1242.0), Power: ptr(uint16(220)),
	})
	// Third record with out-of-range values: must clamp, not wrap.
	e.WriteRecord(Record{
		Timestamp: Timestamp(start + 3),
		Lat:       ptr(180.0), Lon: ptr(-180.0), Altitude: ptr(20000.0),
		Distance: ptr(1e9), Speed: ptr(500.0),
	})
	e.WriteEvent(Event{Timestamp: Timestamp(start + 3), Event: EventTimer, EventType: EventTypeStop})

	stats := LapStats{
		MessageIndex: 0, Timestamp: Timestamp(start + 3), StartTime: Timestamp(start),
		ElapsedMS: 3000, TimerMS: 2500,
		Distance: ptr(1242.0), Calories: ptr(uint16(12)),
		AvgSpeed: ptr(8.1), MaxSpeed: ptr(9.9),
		AvgHR: ptr(uint8(140)), MaxHR: ptr(uint8(150)),
		AvgCadence: ptr(uint8(85)), MaxCadence: ptr(uint8(95)),
		AvgPower: ptr(uint16(200)), MaxPower: ptr(uint16(260)),
		Ascent: ptr(uint16(12)), Descent: ptr(uint16(4)),
	}
	e.WriteLap(stats)
	e.WriteSession(Session{LapStats: stats, NumLaps: 1, FirstLapIndex: 0, SubSport: SubSportIndoorCycling})
	e.WriteActivity(Activity{Timestamp: Timestamp(start + 3), TimerMS: 2500, NumSessions: 1, Type: ActivityTypeManual, LocalTimestamp: Timestamp(start + 3 + 3600)})

	msgs := fittest.Parse(t, e.Bytes())

	if len(msgs) == 0 || !msgs[0].IsDef || msgs[0].Global != mesgFileID {
		t.Fatalf("first message must be the file_id definition")
	}
	fid := fittest.Data(msgs, mesgFileID)
	if len(fid) != 1 {
		t.Fatalf("want one file_id, got %d", len(fid))
	}
	if got := fid[0].U8(t, 0); got != FileActivity {
		t.Errorf("file type = %d", got)
	}
	if got := fid[0].U32(t, 4); got != Timestamp(start) {
		t.Errorf("time_created = %d", got)
	}

	events := fittest.Data(msgs, mesgEvent)
	if len(events) != 2 {
		t.Fatalf("want two events, got %d", len(events))
	}
	if events[0].U8(t, 0) != EventTimer || events[0].U8(t, 1) != EventTypeStart {
		t.Errorf("first event is not timer/start")
	}
	if events[1].U8(t, 1) != EventTypeStop {
		t.Errorf("second event is not timer/stop")
	}

	recs := fittest.Data(msgs, mesgRecord)
	if len(recs) != 3 {
		t.Fatalf("want three records, got %d", len(recs))
	}
	if got, want := len(recs[0].Fields), 10; got != want {
		t.Errorf("record has %d fields, want %d", got, want)
	}
	if got, want := recs[0].U32(t, 253), Timestamp(start+1); got != want {
		t.Errorf("timestamp = %d, want %d", got, want)
	}
	if got, want := recs[0].I32(t, 0), int32(math.Round(lat*(1<<31)/180)); got != want {
		t.Errorf("position_lat = %d, want %d", got, want)
	}
	if got, want := recs[0].I32(t, 1), int32(math.Round(lon*(1<<31)/180)); got != want {
		t.Errorf("position_long = %d, want %d", got, want)
	}
	if got, want := recs[0].U16(t, 2), uint16(math.Round((alt+500)*5)); got != want {
		t.Errorf("altitude = %d, want %d", got, want)
	}
	if got := recs[0].U8(t, 3); got != 142 {
		t.Errorf("heart_rate = %d", got)
	}
	if got := recs[0].U8(t, 4); got != 88 {
		t.Errorf("cadence = %d", got)
	}
	if got, want := recs[0].U32(t, 5), uint32(123450); got != want {
		t.Errorf("distance = %d, want %d", got, want)
	}
	if got, want := recs[0].U16(t, 6), uint16(8333); got != want {
		t.Errorf("speed = %d, want %d", got, want)
	}
	if got := recs[0].U16(t, 7); got != 215 {
		t.Errorf("power = %d", got)
	}
	if got, want := recs[0].I16(t, 9), int16(-325); got != want {
		t.Errorf("grade = %d, want %d", got, want)
	}

	// Missing values.
	if got := recs[1].I32(t, 0); got != math.MaxInt32 {
		t.Errorf("missing lat = %d, want invalid", got)
	}
	if got := recs[1].U16(t, 2); got != InvalidUint16 {
		t.Errorf("missing altitude = %#x, want invalid", got)
	}
	if got := recs[1].U16(t, 6); got != InvalidUint16 {
		t.Errorf("missing speed = %#x, want invalid", got)
	}
	if got := recs[1].I16(t, 9); got != math.MaxInt16 {
		t.Errorf("missing grade = %d, want invalid", got)
	}

	// Clamping.
	if got := recs[2].I32(t, 0); got != math.MaxInt32-1 {
		t.Errorf("lat 180 = %d, want clamp", got)
	}
	if got := recs[2].I32(t, 1); got != math.MinInt32 {
		t.Errorf("lon -180 = %d, want clamp", got)
	}
	if got := recs[2].U16(t, 2); got != InvalidUint16-1 {
		t.Errorf("altitude 20000 = %d, want clamp", got)
	}
	if got := recs[2].U32(t, 5); got != InvalidUint32-1 {
		t.Errorf("distance 1e9 = %d, want clamp", got)
	}
	if got := recs[2].U16(t, 6); got != InvalidUint16-1 {
		t.Errorf("speed 500 = %d, want clamp", got)
	}

	laps := fittest.Data(msgs, mesgLap)
	sessions := fittest.Data(msgs, mesgSession)
	activities := fittest.Data(msgs, mesgActivity)
	if len(laps) != 1 || len(sessions) != 1 || len(activities) != 1 {
		t.Fatalf("want one lap/session/activity, got %d/%d/%d", len(laps), len(sessions), len(activities))
	}
	// Lap and session share the totals but number the statistics differently.
	for name, m := range map[string]fittest.Msg{"lap": laps[0], "session": sessions[0]} {
		if got := m.U32(t, 8); got != 2500 {
			t.Errorf("%s total_timer_time = %d", name, got)
		}
		if got := m.U32(t, 9); got != 124200 {
			t.Errorf("%s total_distance = %d", name, got)
		}
		if got := m.U16(t, 11); got != 12 {
			t.Errorf("%s total_calories = %d", name, got)
		}
	}
	lap := laps[0]
	if got := lap.U16(t, 13); got != 8100 {
		t.Errorf("lap avg_speed = %d", got)
	}
	if got := lap.U16(t, 14); got != 9900 {
		t.Errorf("lap max_speed = %d", got)
	}
	if got := lap.U8(t, 15); got != 140 {
		t.Errorf("lap avg_heart_rate = %d", got)
	}
	if got := lap.U8(t, 16); got != 150 {
		t.Errorf("lap max_heart_rate = %d", got)
	}
	if got := lap.U8(t, 17); got != 85 {
		t.Errorf("lap avg_cadence = %d", got)
	}
	if got := lap.U8(t, 18); got != 95 {
		t.Errorf("lap max_cadence = %d", got)
	}
	if got := lap.U16(t, 19); got != 200 {
		t.Errorf("lap avg_power = %d", got)
	}
	if got := lap.U16(t, 20); got != 260 {
		t.Errorf("lap max_power = %d", got)
	}
	if got := lap.U16(t, 21); got != 12 {
		t.Errorf("lap total_ascent = %d", got)
	}
	if got := lap.U16(t, 22); got != 4 {
		t.Errorf("lap total_descent = %d", got)
	}
	if got := lap.U8(t, 0); got != EventLap {
		t.Errorf("lap event = %d", got)
	}
	if got := lap.U8(t, 25); got != SportCycling {
		t.Errorf("lap sport = %d", got)
	}
	if _, ok := lap.Fields[24]; ok {
		t.Error("lap must not carry a field 24: it is the lap trigger")
	}
	sess := sessions[0]
	if got := sess.U16(t, 14); got != 8100 {
		t.Errorf("session avg_speed = %d", got)
	}
	if got := sess.U16(t, 15); got != 9900 {
		t.Errorf("session max_speed = %d", got)
	}
	if got := sess.U8(t, 16); got != 140 {
		t.Errorf("session avg_heart_rate = %d", got)
	}
	if got := sess.U8(t, 17); got != 150 {
		t.Errorf("session max_heart_rate = %d", got)
	}
	if got := sess.U8(t, 18); got != 85 {
		t.Errorf("session avg_cadence = %d", got)
	}
	if got := sess.U8(t, 19); got != 95 {
		t.Errorf("session max_cadence = %d", got)
	}
	if got := sess.U16(t, 20); got != 200 {
		t.Errorf("session avg_power = %d", got)
	}
	if got := sess.U16(t, 21); got != 260 {
		t.Errorf("session max_power = %d", got)
	}
	if got := sess.U16(t, 22); got != 12 {
		t.Errorf("session total_ascent = %d", got)
	}
	if got := sess.U16(t, 23); got != 4 {
		t.Errorf("session total_descent = %d", got)
	}
	if got := sessions[0].U8(t, 0); got != EventSession {
		t.Errorf("session event = %d", got)
	}
	if got := sessions[0].U8(t, 5); got != SportCycling {
		t.Errorf("session sport = %d", got)
	}
	if got := sessions[0].U8(t, 6); got != SubSportIndoorCycling {
		t.Errorf("session sub_sport = %d", got)
	}
	if got := sessions[0].U16(t, 26); got != 1 {
		t.Errorf("num_laps = %d", got)
	}
	if got := activities[0].U32(t, 0); got != 2500 {
		t.Errorf("activity total_timer_time = %d", got)
	}
	if got := activities[0].U32(t, 5); got != Timestamp(start+3+3600) {
		t.Errorf("activity local_timestamp = %d", got)
	}
	if got := activities[0].U8(t, 3); got != EventActivity {
		t.Errorf("activity event = %d", got)
	}
}

func TestEncodeLongitudeAtAntimeridian(t *testing.T) {
	const degreesPerSemicircle = 180.0 / (1 << 31)
	tests := []struct {
		name string
		lon  *float64
		want int32
	}{
		{"east antimeridian", ptr(180.0), math.MaxInt32 - 1},
		{"rounds to reserved code", ptr(math.MaxInt32 * degreesPerSemicircle), math.MaxInt32 - 1},
		{"largest valid code", ptr((math.MaxInt32 - 1) * degreesPerSemicircle), math.MaxInt32 - 1},
		{"west antimeridian", ptr(-180.0), math.MinInt32},
		{"prime meridian", ptr(0.0), 0},
		{"absent", nil, math.MaxInt32},
		{"non-finite", ptr(math.Inf(1)), math.MaxInt32},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := New()
			e.WriteRecord(Record{Timestamp: 1, Lat: ptr(10.0), Lon: tt.lon})
			records := fittest.Data(fittest.Parse(t, e.Bytes()), mesgRecord)
			if len(records) != 1 {
				t.Fatalf("got %d records, want 1", len(records))
			}
			if got := records[0].I32(t, 1); got != tt.want {
				t.Errorf("encoded longitude = %d, want %d", got, tt.want)
			}
		})
	}
}

func TestDefinitionsWrittenOnce(t *testing.T) {
	e := New()
	e.WriteFileID(FileID{Type: FileActivity})
	for i := 0; i < 5; i++ {
		e.WriteRecord(Record{Timestamp: uint32(i)})
	}
	msgs := fittest.Parse(t, e.Bytes())
	defs := 0
	for _, m := range msgs {
		if m.IsDef {
			defs++
		}
	}
	if defs != 2 {
		t.Errorf("got %d definition messages, want 2 (file_id and record)", defs)
	}
}

func TestWriteSessionSubSport(t *testing.T) {
	e := New()
	e.WriteSession(Session{SubSport: SubSportIndoorCycling})
	e.WriteSession(Session{SubSport: SubSportVirtualActivity})
	sessions := fittest.Data(fittest.Parse(t, e.Bytes()), mesgSession)
	if len(sessions) != 2 {
		t.Fatalf("want two sessions, got %d", len(sessions))
	}
	for i, want := range []uint8{SubSportIndoorCycling, SubSportVirtualActivity} {
		if got := sessions[i].U8(t, 6); got != want {
			t.Errorf("session %d sub_sport = %d, want %d", i, got, want)
		}
		if got := sessions[i].U8(t, 5); got != SportCycling {
			t.Errorf("session %d sport = %d", i, got)
		}
	}
}

func TestWriteSessionNeedsSubSport(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("WriteSession accepted a zero sub-sport")
		}
	}()
	New().WriteSession(Session{})
}

func TestBytesDoesNotMutateEncoder(t *testing.T) {
	e := New()
	e.WriteFileID(FileID{Type: FileActivity})
	first := e.Bytes()
	second := e.Bytes()
	if !bytes.Equal(first, second) {
		t.Fatal("Bytes must be repeatable")
	}
	e.WriteRecord(Record{Timestamp: 1})
	if len(e.Bytes()) <= len(first) {
		t.Fatal("encoder must keep growing after Bytes")
	}
}
