package ftms

import (
	"encoding/binary"
	"math"
	"reflect"
	"testing"
)

// The fixtures mirror web/static/js/ftms.test.js so the Go port and the
// browser implementation are checked against the same recorded bytes.

// Indoor Bike Data: speed, cadence, distance, power, energy, heart rate,
// elapsed time.
const fullFlags = 0x04 | 0x10 | 0x40 | 0x100 | 0x200 | 0x800

var full = []byte{
	0x54, 0x0b, // flags 0x0b54
	0xb8, 0x0b, // speed 30.00 km/h
	0xb4, 0x00, // cadence 90 rpm
	0x40, 0xe2, 0x01, // distance 123456 m
	0xfa, 0x00, // power 250 W
	0x7b, 0x00, // total energy 123 kcal
	0x58, 0x02, // energy per hour 600 kcal
	0x0a,       // energy per minute 10 kcal
	0x91,       // heart rate 145 bpm
	0x10, 0x0e, // elapsed time 3600 s
}

func TestIndoorBikeDataSpeedOnly(t *testing.T) {
	d := ParseIndoorBikeData([]byte{0x00, 0x00, 0xc4, 0x09})
	if d == nil {
		t.Fatal("expected a parse result")
	}
	if d.Flags != 0 {
		t.Errorf("flags = %#x, want 0", d.Flags)
	}
	if d.Speed == nil || *d.Speed != 25 {
		t.Errorf("speed = %v, want 25", d.Speed)
	}
	if !reflect.DeepEqual(d.Present, map[string]bool{"speed": true}) {
		t.Errorf("present = %v", d.Present)
	}
	if d.Truncated {
		t.Error("truncated = true, want false")
	}
}

func TestIndoorBikeDataEveryField(t *testing.T) {
	d := ParseIndoorBikeData(full)
	if d == nil {
		t.Fatal("expected a parse result")
	}
	if d.Flags != fullFlags {
		t.Errorf("flags = %#x, want %#x", d.Flags, fullFlags)
	}
	checks := []struct {
		name string
		got  any
		want any
	}{
		{"speed", d.Speed, 30.0},
		{"cadence", d.Cadence, 90.0},
		{"distance", d.Distance, uint32(123456)},
		{"power", d.Power, 250},
		{"energy", d.Energy, uint16(123)},
		{"energyPerHour", d.EnergyPerHour, uint16(600)},
		{"energyPerMinute", d.EnergyPerMinute, uint8(10)},
		{"heartRate", d.HeartRate, uint8(145)},
		{"elapsedTime", d.ElapsedTime, uint16(3600)},
	}
	for _, c := range checks {
		got := deref(c.got)
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s = %v, want %v", c.name, got, c.want)
		}
		if !d.Present[c.name] {
			t.Errorf("present[%q] = false, want true", c.name)
		}
	}
	if d.Length != len(full) {
		t.Errorf("length = %d, want %d", d.Length, len(full))
	}
	if d.Truncated {
		t.Error("truncated = true, want false")
	}
	for _, name := range []string{"avgSpeed", "avgCadence", "resistance", "avgPower", "met", "remainingTime"} {
		if d.Present[name] {
			t.Errorf("present[%q] = true, want absent", name)
		}
	}
}

func TestIndoorBikeDataMoreDataBitHidesSpeed(t *testing.T) {
	d := ParseIndoorBikeData([]byte{0x41, 0x00, 0xfa, 0x00})
	if d.Present["speed"] {
		t.Error("speed present, want absent")
	}
	if d.Power == nil || *d.Power != 250 {
		t.Errorf("power = %v, want 250", d.Power)
	}
}

func TestIndoorBikeDataNegativePower(t *testing.T) {
	d := ParseIndoorBikeData([]byte{0x41, 0x00, 0xce, 0xff})
	if d.Power == nil || *d.Power != -50 {
		t.Errorf("power = %v, want -50", d.Power)
	}
}

func TestIndoorBikeDataResistanceRawByte(t *testing.T) {
	d := ParseIndoorBikeData([]byte{0x20, 0x00, 0x00, 0x00, 0x25})
	if d.Resistance == nil || *d.Resistance != 37 {
		t.Errorf("resistance = %v, want 37", d.Resistance)
	}
	if d.Speed == nil || *d.Speed != 0 {
		t.Errorf("speed = %v, want 0", d.Speed)
	}
}

func TestIndoorBikeDataEnergyUnavailable(t *testing.T) {
	d := ParseIndoorBikeData([]byte{0x01, 0x01, 0xff, 0xff, 0xff, 0xff, 0xff})
	if !d.Present["energy"] {
		t.Error("energy present = false, want true")
	}
	if d.Energy != nil || d.EnergyPerHour != nil || d.EnergyPerMinute != nil {
		t.Errorf("energy fields = %v/%v/%v, want all nil",
			d.Energy, d.EnergyPerHour, d.EnergyPerMinute)
	}
}

func TestIndoorBikeDataTruncatedKeepsWhatItHas(t *testing.T) {
	d := ParseIndoorBikeData([]byte{0x54, 0x0b, 0xb8, 0x0b, 0xb4})
	if d.Speed == nil || *d.Speed != 30 {
		t.Errorf("speed = %v, want 30", d.Speed)
	}
	if d.Present["cadence"] {
		t.Error("cadence present, want absent")
	}
	if d.Truncated {
		t.Error("truncated = true, want false")
	}
	// A trailing byte that no flag explains is reported, not consumed.
	extra := ParseIndoorBikeData([]byte{0x00, 0x00, 0xc4, 0x09, 0xff})
	if extra.Speed == nil || *extra.Speed != 25 {
		t.Errorf("extra speed = %v, want 25", extra.Speed)
	}
	if !extra.Truncated {
		t.Error("extra truncated = false, want true")
	}
}

func TestIndoorBikeDataShortPackets(t *testing.T) {
	if ParseIndoorBikeData([]byte{}) != nil {
		t.Error("empty packet parsed, want nil")
	}
	if ParseIndoorBikeData([]byte{0x00}) != nil {
		t.Error("one-byte packet parsed, want nil")
	}
}

func TestDescribeIndoorBikeFlags(t *testing.T) {
	got := DescribeIndoorBikeFlags(fullFlags)
	want := []string{
		"instantaneous speed", "instantaneous cadence", "total distance",
		"instantaneous power", "expended energy", "heart rate", "elapsed time",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("names = %v, want %v", got, want)
	}
	if names := DescribeIndoorBikeFlags(0x01); len(names) != 0 {
		t.Errorf("names = %v, want none", names)
	}
}

func TestHeartRate8Bit(t *testing.T) {
	d := ParseHeartRate([]byte{0x00, 0x48})
	if d == nil {
		t.Fatal("expected a parse result")
	}
	if d.HeartRate != 72 {
		t.Errorf("heartRate = %d, want 72", d.HeartRate)
	}
	if d.ContactSupported {
		t.Error("contactSupported = true, want false")
	}
	if d.Contact != nil {
		t.Errorf("contact = %v, want nil", *d.Contact)
	}
	if d.EnergyExpended != nil {
		t.Errorf("energyExpended = %v, want nil", *d.EnergyExpended)
	}
	if len(d.RR) != 0 {
		t.Errorf("rr = %v, want empty", d.RR)
	}
}

func TestHeartRate16Bit(t *testing.T) {
	d := ParseHeartRate([]byte{0x01, 0x2c, 0x01})
	if d == nil || d.HeartRate != 300 {
		t.Errorf("heartRate = %v, want 300", d)
	}
}

func TestHeartRateSensorContact(t *testing.T) {
	if d := ParseHeartRate([]byte{0x06, 0x48}); d.Contact == nil || !*d.Contact {
		t.Errorf("contact = %v, want true", d.Contact)
	}
	if d := ParseHeartRate([]byte{0x04, 0x48}); d.Contact == nil || *d.Contact {
		t.Errorf("contact = %v, want false", d.Contact)
	}
}

func TestHeartRateEnergyAndRR(t *testing.T) {
	d := ParseHeartRate([]byte{0x18, 0x80, 0x2c, 0x01, 0x00, 0x04, 0x80, 0x03})
	if d.HeartRate != 128 {
		t.Errorf("heartRate = %d, want 128", d.HeartRate)
	}
	if d.EnergyExpended == nil || *d.EnergyExpended != 300 {
		t.Errorf("energyExpended = %v, want 300", d.EnergyExpended)
	}
	if !reflect.DeepEqual(d.RR, []float64{1, 0.875}) {
		t.Errorf("rr = %v, want [1 0.875]", d.RR)
	}
}

func TestHeartRateMalformed(t *testing.T) {
	if ParseHeartRate([]byte{0x00}) != nil {
		t.Error("one-byte packet parsed, want nil")
	}
	if ParseHeartRate([]byte{0x01, 0x2c}) != nil {
		t.Error("cut 16-bit value parsed, want nil")
	}
}

func TestCSCCrankOnlyAndBoth(t *testing.T) {
	crank := ParseCSC([]byte{0x02, 0xe8, 0x03, 0x00, 0x02})
	if crank == nil {
		t.Fatal("expected a parse result")
	}
	if crank.WheelRevs != nil {
		t.Errorf("wheelRevs = %v, want nil", *crank.WheelRevs)
	}
	if crank.CrankRevs == nil || *crank.CrankRevs != 1000 {
		t.Errorf("crankRevs = %v, want 1000", crank.CrankRevs)
	}
	if crank.CrankTime == nil || *crank.CrankTime != 512 {
		t.Errorf("crankTime = %v, want 512", crank.CrankTime)
	}

	both := ParseCSC([]byte{0x03, 0x70, 0x11, 0x01, 0x00, 0x00, 0x04, 0x0a, 0x00, 0x00, 0x08})
	if both.WheelRevs == nil || *both.WheelRevs != 70000 {
		t.Errorf("wheelRevs = %v, want 70000", both.WheelRevs)
	}
	if both.WheelTime == nil || *both.WheelTime != 1024 {
		t.Errorf("wheelTime = %v, want 1024", both.WheelTime)
	}
	if both.CrankRevs == nil || *both.CrankRevs != 10 {
		t.Errorf("crankRevs = %v, want 10", both.CrankRevs)
	}
	if both.CrankTime == nil || *both.CrankTime != 2048 {
		t.Errorf("crankTime = %v, want 2048", both.CrankTime)
	}

	if ParseCSC([]byte{0x03, 0x00}) != nil {
		t.Error("cut wheel data parsed, want nil")
	}
	if ParseCSC([]byte{}) != nil {
		t.Error("empty packet parsed, want nil")
	}
}

func TestCyclingPowerInstantaneousOnly(t *testing.T) {
	d := ParseCyclingPower([]byte{0x00, 0x00, 0xfa, 0x00})
	if d == nil {
		t.Fatal("expected a parse result")
	}
	if d.Flags != 0 || d.Power != 250 || d.Length != 4 || d.Truncated {
		t.Errorf("got %+v", d)
	}
}

func TestCyclingPowerNegativeAndAllFields(t *testing.T) {
	neg := ParseCyclingPower([]byte{0x00, 0x00, 0xce, 0xff})
	if neg.Power != -50 {
		t.Errorf("power = %d, want -50", neg.Power)
	}

	// Flags 0x0001 | 0x0004 | 0x0010 | 0x0020 | 0x0040 | 0x0080 | 0x0100 |
	// 0x0200 | 0x0400 | 0x0800.
	flags := uint16(0x0ff5)
	bytes := make([]byte, 4)
	binary.LittleEndian.PutUint16(bytes, flags)
	bytes[2], bytes[3] = 0x2c, 0x01                           // power 300 W
	bytes = append(bytes, 0x32)                               // pedal power balance
	bytes = append(bytes, 0x00, 0x10)                         // accumulated torque
	bytes = append(bytes, 0x70, 0x11, 0x01, 0x00, 0x00, 0x04) // wheel revs and event time
	bytes = append(bytes, 0x0a, 0x00, 0x00, 0x08)             // crank revs and event time
	bytes = append(bytes, 0xd0, 0x07, 0x00, 0x00)             // extreme force magnitudes
	bytes = append(bytes, 0x20, 0x00, 0x00, 0x00)             // extreme torque magnitudes
	bytes = append(bytes, 0x01, 0x20, 0x03)                   // extreme angles
	bytes = append(bytes, 0x5a, 0x00)                         // top dead spot angle
	bytes = append(bytes, 0x2c, 0x01)                         // bottom dead spot angle
	bytes = append(bytes, 0x88, 0x13)                         // accumulated energy
	d := ParseCyclingPower(bytes)
	if d.Power != 300 {
		t.Errorf("power = %d, want 300", d.Power)
	}
	if d.Length != len(bytes) {
		t.Errorf("length = %d, want %d", d.Length, len(bytes))
	}
	if d.Truncated {
		t.Error("truncated = true, want false")
	}

	// A crank-only packet (the common pedal meter shape) skips nothing.
	crank := ParseCyclingPower([]byte{0x20, 0x00, 0xf4, 0x01, 0x0a, 0x00, 0x00, 0x08})
	if crank.Power != 500 || crank.Length != 8 || crank.Truncated {
		t.Errorf("crank packet = %+v", crank)
	}

	// A packet with extra bytes no flag explains is reported, not consumed.
	extra := ParseCyclingPower([]byte{0x00, 0x00, 0xfa, 0x00, 0xff})
	if extra.Power != 250 || !extra.Truncated {
		t.Errorf("extra packet = %+v", extra)
	}

	// Short packets have no power to read.
	if ParseCyclingPower([]byte{}) != nil {
		t.Error("empty packet parsed, want nil")
	}
	if ParseCyclingPower([]byte{0x00, 0x00, 0xfa}) != nil {
		t.Error("three-byte packet parsed, want nil")
	}
	// Optional fields cut short still keep the power and the declared length.
	cut := ParseCyclingPower([]byte{0x10, 0x00, 0xfa, 0x00, 0x01})
	if cut.Power != 250 || cut.Length != 5 {
		t.Errorf("cut packet = %+v", cut)
	}
}

func TestCrankCadence(t *testing.T) {
	// One revolution in 510/1024 s is 120.47 rpm.
	rpm, ok := CrankCadence(
		&CSCData{CrankRevs: uint16p(100), CrankTime: uint16p(1000)},
		&CSCData{CrankRevs: uint16p(101), CrankTime: uint16p(1510)},
	)
	if !ok || math.Abs(rpm-120.47) > 0.01 {
		t.Errorf("rpm = %v, %v; want 120.47", rpm, ok)
	}
	// Counter wrap-around: 65535 -> 0 is one revolution in 535/1024 s.
	wrapped, ok := CrankCadence(
		&CSCData{CrankRevs: uint16p(65535), CrankTime: uint16p(65000)},
		&CSCData{CrankRevs: uint16p(0), CrankTime: uint16p(65535)},
	)
	if !ok || math.Abs(wrapped-114.84) > 0.01 {
		t.Errorf("wrapped = %v, %v; want 114.84", wrapped, ok)
	}
	if _, ok := CrankCadence(
		&CSCData{CrankRevs: uint16p(1), CrankTime: uint16p(5)},
		&CSCData{CrankRevs: uint16p(1), CrankTime: uint16p(5)},
	); ok {
		t.Error("zero ticks gave a cadence")
	}
	if _, ok := CrankCadence(nil, &CSCData{CrankRevs: uint16p(1), CrankTime: uint16p(5)}); ok {
		t.Error("nil prev gave a cadence")
	}
	if _, ok := CrankCadence(
		&CSCData{CrankRevs: uint16p(1), CrankTime: uint16p(5)},
		&CSCData{CrankTime: uint16p(5)},
	); ok {
		t.Error("missing crankRevs gave a cadence")
	}
}

func TestFeaturesMachineAndTargetBits(t *testing.T) {
	f := ParseFeatures([]byte{0x02, 0x40, 0x00, 0x00, 0x0c, 0x20, 0x00, 0x00})
	if !f.Machine["cadence"] {
		t.Error("machine.cadence = false, want true")
	}
	if !f.Machine["power measurement"] {
		t.Error("machine.power measurement = false, want true")
	}
	if f.Machine["average speed"] {
		t.Error("machine.average speed = true, want false")
	}
	if !f.Target["resistance target"] {
		t.Error("target.resistance target = false, want true")
	}
	if !f.Target["power target"] {
		t.Error("target.power target = false, want true")
	}
	if !f.Target["indoor bike simulation"] {
		t.Error("target.indoor bike simulation = false, want true")
	}
	if f.Target["speed target"] {
		t.Error("target.speed target = true, want false")
	}
}

func TestFeaturesShortReads(t *testing.T) {
	none := ParseFeatures([]byte{})
	if none.MachineRaw != 0 || none.TargetRaw != 0 {
		t.Errorf("empty read = %+v", none)
	}
	machineOnly := ParseFeatures([]byte{0x02, 0x00, 0x00, 0x00})
	if !machineOnly.Machine["cadence"] {
		t.Error("machine.cadence = false, want true")
	}
	if machineOnly.TargetRaw != 0 {
		t.Errorf("targetRaw = %d, want 0", machineOnly.TargetRaw)
	}
}

func TestSupportedRanges(t *testing.T) {
	incl := ParseInclinationRange([]byte{0x9c, 0xff, 0x3c, 0x00, 0x01, 0x00})
	if incl == nil || *incl != (InclinationRange{Min: -10, Max: 6, Inc: 0.1}) {
		t.Errorf("inclination = %+v", incl)
	}
	power := ParsePowerRange([]byte{0x00, 0x00, 0xd0, 0x07, 0x01, 0x00})
	if power == nil || *power != (PowerRange{Min: 0, Max: 2000, Inc: 1}) {
		t.Errorf("power = %+v", power)
	}
	speed := ParseSpeedRange([]byte{0x00, 0x00, 0x40, 0x1f, 0x0a, 0x00})
	if speed == nil || *speed != (SpeedRange{Min: 0, Max: 80, Inc: 0.1}) {
		t.Errorf("speed = %+v", speed)
	}
	res := ParseResistanceRange([]byte{0x00, 0x64, 0x01})
	if res == nil || *res != (ResistanceRange{Min: 0, Max: 100, Inc: 1}) {
		t.Errorf("resistance = %+v", res)
	}
	if ParseInclinationRange([]byte{0x00, 0x00}) != nil {
		t.Error("short inclination parsed, want nil")
	}
	if ParsePowerRange([]byte{0x00, 0x00, 0x00}) != nil {
		t.Error("short power parsed, want nil")
	}
	if ParseSpeedRange([]byte{}) != nil {
		t.Error("empty speed parsed, want nil")
	}
	if ParseResistanceRange([]byte{0x00, 0x01}) != nil {
		t.Error("short resistance parsed, want nil")
	}
}

func TestFitnessMachineStatus(t *testing.T) {
	pause := ParseStatus([]byte{0x02, 0x02})
	if pause.Name != "stopped or paused by the user" {
		t.Errorf("name = %q", pause.Name)
	}
	if pause.Param == nil || pause.Param.ControlName != Pause {
		t.Errorf("param = %+v, want controlName pause", pause.Param)
	}
	if s := ParseStatus([]byte{0x02, 0x01}); s.Param.ControlName != Stop {
		t.Errorf("controlName = %q, want stop", s.Param.ControlName)
	}

	if s := ParseStatus([]byte{0x04}); s.Name != "started or resumed by the user" {
		t.Errorf("name = %q", s.Name)
	}
	if s := ParseStatus([]byte{0x06, 0x32, 0x00}); s.Param.Incline == nil || *s.Param.Incline != 5 {
		t.Errorf("incline = %v, want 5", s.Param.Incline)
	}
	if s := ParseStatus([]byte{0x07, 0x32}); s.Param.Resistance == nil || *s.Param.Resistance != 5 {
		t.Errorf("resistance = %v, want 5", s.Param.Resistance)
	}
	if s := ParseStatus([]byte{0x08, 0xc8, 0x00}); s.Param.Power == nil || *s.Param.Power != 200 {
		t.Errorf("power = %v, want 200", s.Param.Power)
	}
	if s := ParseStatus([]byte{0x05, 0xb8, 0x0b}); s.Param.Speed == nil || *s.Param.Speed != 30 {
		t.Errorf("speed = %v, want 30", s.Param.Speed)
	}

	sim := ParseStatus([]byte{0x12, 0x00, 0x00, 0xe8, 0x03, 0x28, 0x21})
	want := &StatusParam{
		WindSpeed: float64p(0), Grade: float64p(10), Crr: float64p(0.004), Cw: float64p(0.33),
	}
	if !reflect.DeepEqual(sim.Param, want) {
		t.Errorf("sim param = %+v, want %+v", sim.Param, want)
	}

	if s := ParseStatus([]byte{0xff}); s.Name != "control permission lost" {
		t.Errorf("name = %q", s.Name)
	}
	if s := ParseStatus([]byte{0x77, 0x01, 0x02}); s.Name != "unknown status" {
		t.Errorf("name = %q", s.Name)
	}
	if ParseStatus([]byte{}) != nil {
		t.Error("empty packet parsed, want nil")
	}
}

func TestTrainingStatus(t *testing.T) {
	withString := ParseTrainingStatus([]byte{0x01, 0x02, 0x57, 0x61, 0x72, 0x6d, 0x00})
	if withString.Name != "warming up" {
		t.Errorf("name = %q", withString.Name)
	}
	if withString.String == nil || *withString.String != "Warm" {
		t.Errorf("string = %v, want Warm", withString.String)
	}
	plain := ParseTrainingStatus([]byte{0x00, 0x0d})
	if plain.Name != "manual mode (quick start)" {
		t.Errorf("name = %q", plain.Name)
	}
	if plain.String != nil {
		t.Errorf("string = %q, want nil", *plain.String)
	}
	if s := ParseTrainingStatus([]byte{0x00, 0x20}); s.Name != "reserved" {
		t.Errorf("name = %q, want reserved", s.Name)
	}
	if ParseTrainingStatus([]byte{0x00}) != nil {
		t.Error("one-byte packet parsed, want nil")
	}
}

func TestControlPointResponses(t *testing.T) {
	ok := ParseControlResponse([]byte{0x80, 0x11, 0x01})
	if ok == nil || !ok.OK {
		t.Fatalf("response = %+v, want ok", ok)
	}
	if ok.RequestOp != 0x11 {
		t.Errorf("requestOp = %#x", ok.RequestOp)
	}
	if ok.RequestName != "set indoor bike simulation parameters" {
		t.Errorf("requestName = %q", ok.RequestName)
	}

	unsupported := ParseControlResponse([]byte{0x80, 0x05, 0x02})
	if unsupported.OK || unsupported.ResultName != "opcode not supported" {
		t.Errorf("unsupported = %+v", unsupported)
	}
	denied := ParseControlResponse([]byte{0x80, 0x00, 0x05})
	if denied.ResultName != "control not permitted" {
		t.Errorf("denied = %+v", denied)
	}

	if ParseControlResponse([]byte{0x80, 0x11}) != nil {
		t.Error("two-byte response parsed, want nil")
	}
	if ParseControlResponse([]byte{0x11, 0x11, 0x01}) != nil {
		t.Error("non-response parsed, want nil")
	}
}

func TestControlPointCommands(t *testing.T) {
	cmds := []struct {
		got  []byte
		want []byte
	}{
		{RequestControl(), []byte{0x00}},
		{Reset(), []byte{0x01}},
		{StartResume(), []byte{0x07}},
		{StopPause(Pause), []byte{0x08, 0x02}},
		{StopPause(Stop), []byte{0x08, 0x01}},
		{SetTargetPower(200), []byte{0x05, 0xc8, 0x00}},
		{SetTargetPower(-5), []byte{0x05, 0xfb, 0xff}},
		{SetTargetPower(40000), []byte{0x05, 0xff, 0x7f}},
		{SetTargetResistance(5), []byte{0x04, 0x32}},
		{SetTargetResistance(2.54), []byte{0x04, 0x19}},
		{SetTargetResistance(30), []byte{0x04, 0xff}},
		{SetTargetResistance(-1), []byte{0x04, 0x00}},
	}
	for _, c := range cmds {
		if !reflect.DeepEqual(c.got, c.want) {
			t.Errorf("got % x, want % x", c.got, c.want)
		}
	}
}

func TestSimulationParameters(t *testing.T) {
	cmds := []struct {
		got  []byte
		want []byte
	}{
		{SetSimulationParameters(0, 3.25, 0.004, 0.33),
			[]byte{0x11, 0x00, 0x00, 0x45, 0x01, 0x28, 0x21}},
		// -2500 and -250 as little-endian two's complement.
		{SetSimulationParameters(-2.5, -2.5, 0.004, 0.33),
			[]byte{0x11, 0x3c, 0xf6, 0x06, 0xff, 0x28, 0x21}},
		// Out-of-range values clamp to what the fields can carry.
		{SetSimulationParameters(100, 400, 1, 10),
			[]byte{0x11, 0xff, 0x7f, 0xff, 0x7f, 0xff, 0xff}},
		{SetSimulationParameters(math.NaN(), math.NaN(), math.NaN(), math.NaN()),
			[]byte{0x11, 0x00, 0x80, 0x00, 0x80, 0x00, 0x00}},
	}
	for _, c := range cmds {
		if !reflect.DeepEqual(c.got, c.want) {
			t.Errorf("got % x, want % x", c.got, c.want)
		}
	}
}

func TestHexDump(t *testing.T) {
	if s := Hex([]byte{0x0e, 0x10, 0x00, 0xff}, 0); s != "0e 10 00 ff" {
		t.Errorf("hex = %q", s)
	}
	if s := Hex([]byte{0x0e, 0x10, 0x00, 0xff}, 2); s != "00 ff" {
		t.Errorf("hex from 2 = %q", s)
	}
	if s := Hex([]byte{}, 0); s != "" {
		t.Errorf("hex of empty = %q", s)
	}
}

func TestUUIDConstants(t *testing.T) {
	if ServiceFTMS != 0x1826 || ServiceHeartRate != 0x180d ||
		ServiceCSC != 0x1816 || ServicePower != 0x1818 {
		t.Error("service UUIDs changed")
	}
	if CharIndoorBikeData != 0x2ad2 || CharControlPoint != 0x2ad9 ||
		CharStatus != 0x2ada || CharResistanceRange != 0x2ad6 ||
		CharHeartRateMeasurement != 0x2a37 || CharCSCMeasurement != 0x2a5b ||
		CharPowerMeasurement != 0x2a63 {
		t.Error("characteristic UUIDs changed")
	}
}

func TestSpinDownControlAndStatus(t *testing.T) {
	if !reflect.DeepEqual(SpinDown(false), []byte{0x13, 0x01}) {
		t.Errorf("spin down start = % x", SpinDown(false))
	}
	if !reflect.DeepEqual(SpinDown(true), []byte{0x13, 0x02}) {
		t.Errorf("spin down cancel = % x", SpinDown(true))
	}

	requested := ParseStatus([]byte{0x14, 0x01})
	if requested.Name != "spin down status" {
		t.Errorf("name = %q", requested.Name)
	}
	if requested.Param.SpinDown == nil || *requested.Param.SpinDown != 1 {
		t.Errorf("spinDown = %v, want 1", requested.Param.SpinDown)
	}
	if requested.Param.SpinDownState != "requested" {
		t.Errorf("state = %q", requested.Param.SpinDownState)
	}
	states := map[byte]string{0x02: "success", 0x03: "error", 0x04: "intervention required", 0x09: "unknown"}
	for value, want := range states {
		if s := ParseStatus([]byte{0x14, value}); s.Param.SpinDownState != want {
			t.Errorf("state %#x = %q, want %q", value, s.Param.SpinDownState, want)
		}
	}

	bit := uint32(1) << uint(indexOf(TargetFeatures, "spin down"))
	raw := make([]byte, 8)
	binary.LittleEndian.PutUint32(raw[4:], bit)
	if !ParseFeatures(raw).Target["spin down"] {
		t.Error("target.spin down = false, want true")
	}
}

func indexOf(names []string, name string) int {
	for i, n := range names {
		if n == name {
			return i
		}
	}
	return -1
}

func deref(v any) any {
	switch p := v.(type) {
	case *float64:
		if p == nil {
			return nil
		}
		return *p
	case *uint32:
		if p == nil {
			return nil
		}
		return *p
	case *uint16:
		if p == nil {
			return nil
		}
		return *p
	case *uint8:
		if p == nil {
			return nil
		}
		return *p
	case *int:
		if p == nil {
			return nil
		}
		return *p
	}
	return v
}

func uint16p(v uint16) *uint16 { return &v }
