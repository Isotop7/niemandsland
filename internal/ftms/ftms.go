// Package ftms implements the Bluetooth SIG Fitness Machine Service (FTMS)
// protocol helpers: service and characteristic UUIDs, control point op codes,
// packet builders and parsers. Layouts follow the Fitness Machine Service 1.0
// specification: Indoor Bike Data (0x2AD2), Fitness Machine Control Point
// (0x2AD9), Fitness Machine Status (0x2ADA), Heart Rate Measurement (0x2A37),
// CSC Measurement (0x2A5B) and Cycling Power Measurement (0x2A63).
//
// It is a Go port of web/static/js/ftms.js. The browser keeps its own copy
// for Web Bluetooth mode, so the two must stay in agreement; the tests run
// the same recorded-byte fixtures against both implementations. The JSON
// tags mirror the JavaScript property names so parsed values can cross the
// server-sent event transport unchanged.
package ftms

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
	"strings"
)

// GATT service UUIDs (16-bit Bluetooth SIG numbers).
const (
	ServiceFTMS       = 0x1826
	ServiceHeartRate  = 0x180d
	ServiceCSC        = 0x1816
	ServicePower      = 0x1818
	ServiceDeviceInfo = 0x180a
	ServiceBattery    = 0x180f
)

// GATT characteristic UUIDs (16-bit Bluetooth SIG numbers).
const (
	CharFeature              = 0x2acc
	CharIndoorBikeData       = 0x2ad2
	CharTrainingStatus       = 0x2ad3
	CharSpeedRange           = 0x2ad4
	CharInclinationRange     = 0x2ad5
	CharResistanceRange      = 0x2ad6
	CharHeartRateRange       = 0x2ad7
	CharPowerRange           = 0x2ad8
	CharControlPoint         = 0x2ad9
	CharStatus               = 0x2ada
	CharHeartRateMeasurement = 0x2a37
	CharCSCMeasurement       = 0x2a5b
	CharPowerMeasurement     = 0x2a63
	CharManufacturerName     = 0x2a29
	CharModelNumber          = 0x2a24
	CharSerialNumber         = 0x2a25
	CharFirmwareRevision     = 0x2a26
	CharBatteryLevel         = 0x2a19
)

// Fitness Machine Control Point op codes.
const (
	OpRequestControl      = 0x00
	OpReset               = 0x01
	OpSetTargetResistance = 0x04
	OpSetTargetPower      = 0x05
	OpStartResume         = 0x07
	OpStopPause           = 0x08
	OpSetSimParams        = 0x11
	OpSpinDown            = 0x13
	OpResponse            = 0x80
)

// Control point result codes.
const (
	ResultSuccess             = 0x01
	ResultOpcodeNotSupported  = 0x02
	ResultInvalidParameter    = 0x03
	ResultOperationFailed     = 0x04
	ResultControlNotPermitted = 0x05
)

// Stop and Pause are the two Stop or Pause (0x08) parameters.
const (
	Stop  = "stop"
	Pause = "pause"
)

// OpcodeNames maps a control point op code to its human-readable name.
var OpcodeNames = map[uint8]string{
	0x00: "request control",
	0x01: "reset",
	0x02: "set target speed",
	0x03: "set target inclination",
	0x04: "set target resistance",
	0x05: "set target power",
	0x06: "set target heart rate",
	0x07: "start or resume",
	0x08: "stop or pause",
	0x11: "set indoor bike simulation parameters",
	0x12: "set wheel circumference",
	0x13: "spin down control",
	0x14: "set targeted cadence",
}

// ResultNames maps a control point result code to its name.
var ResultNames = map[uint8]string{
	ResultSuccess:             "success",
	ResultOpcodeNotSupported:  "opcode not supported",
	ResultInvalidParameter:    "invalid parameter",
	ResultOperationFailed:     "operation failed",
	ResultControlNotPermitted: "control not permitted",
}

// MachineFeatures names the Fitness Machine Feature machine bits by index.
var MachineFeatures = []string{
	"average speed", "cadence", "total distance", "inclination", "elevation gain", "pace",
	"step count", "resistance level", "stride count", "expended energy", "heart rate",
	"metabolic equivalent", "elapsed time", "remaining time", "power measurement",
	"force on belt", "user data retention",
}

// TargetFeatures names the Fitness Machine Feature target bits by index.
var TargetFeatures = []string{
	"speed target", "inclination target", "resistance target", "power target",
	"heart rate target", "expended energy target", "step number target", "stride number target",
	"distance target", "training time target", "two heart rate zones", "three heart rate zones",
	"five heart rate zones", "indoor bike simulation", "wheel circumference", "spin down",
	"targeted cadence",
}

// StatusNames maps a Fitness Machine Status op code to its name.
var StatusNames = map[uint8]string{
	0x01: "reset",
	0x02: "stopped or paused by the user",
	0x03: "stopped by the safety key",
	0x04: "started or resumed by the user",
	0x05: "target speed changed",
	0x06: "target incline changed",
	0x07: "target resistance level changed",
	0x08: "target power changed",
	0x09: "target heart rate changed",
	0x0a: "targeted expended energy changed",
	0x0b: "targeted number of steps changed",
	0x0c: "targeted number of strides changed",
	0x0d: "targeted distance changed",
	0x0e: "targeted training time changed",
	0x0f: "targeted time in two heart rate zones changed",
	0x10: "targeted time in three heart rate zones changed",
	0x11: "targeted time in five heart rate zones changed",
	0x12: "indoor bike simulation parameters changed",
	0x13: "wheel circumference changed",
	0x14: "spin down status",
	0x15: "targeted cadence changed",
	0xff: "control permission lost",
}

// SpinDownStates maps a Spin Down Status (0x14) parameter value to its name.
var SpinDownStates = map[uint8]string{
	0x01: "requested",
	0x02: "success",
	0x03: "error",
	0x04: "intervention required",
}

// TrainingStatusNames names the Training Status status byte by index.
var TrainingStatusNames = []string{
	"other", "idle", "warming up", "low intensity interval", "high intensity interval",
	"recovery interval", "isometric", "heart rate control", "fitness test",
	"speed outside of control region (low)", "speed outside of control region (high)",
	"cool down", "watt control", "manual mode (quick start)", "pre-workout", "post-workout",
}

// indoorBikeFlags lists the Indoor Bike Data flag bits after bit 0 (which is
// inverted: speed is present when the bit is clear).
var indoorBikeFlags = []struct {
	bit  uint
	name string
}{
	{1, "average speed"},
	{2, "instantaneous cadence"},
	{3, "average cadence"},
	{4, "total distance"},
	{5, "resistance level"},
	{6, "instantaneous power"},
	{7, "average power"},
	{8, "expended energy"},
	{9, "heart rate"},
	{10, "metabolic equivalent"},
	{11, "elapsed time"},
	{12, "remaining time"},
}

// s16 reinterprets a little-endian uint16 as a signed 16-bit value.
func s16(v uint16) int16 { return int16(v) } //nolint:gosec // Two's complement reinterpretation keeps the raw bits.

// IndoorBikeData is a parsed Indoor Bike Data (0x2AD2) packet. Fields appear
// in flag order and every field is optional except the flags themselves; a
// packet that ends early is accepted and the missing fields stay absent.
// Present records which fields the packet carried, mirroring the JavaScript
// shape; the energy fields are present but nil when the machine marks them
// unavailable (0xFFFF).
type IndoorBikeData struct {
	Flags           uint16          `json:"flags"`
	Present         map[string]bool `json:"present"`
	Speed           *float64        `json:"speed"`           // km/h
	AvgSpeed        *float64        `json:"avgSpeed"`        // km/h
	Cadence         *float64        `json:"cadence"`         // rpm
	AvgCadence      *float64        `json:"avgCadence"`      // rpm
	Distance        *uint32         `json:"distance"`        // m
	Resistance      *uint8          `json:"resistance"`      // unitless
	Power           *int            `json:"power"`           // W
	AvgPower        *int            `json:"avgPower"`        // W
	Energy          *uint16         `json:"energy"`          // kcal
	EnergyPerHour   *uint16         `json:"energyPerHour"`   // kcal/h
	EnergyPerMinute *uint8          `json:"energyPerMinute"` // kcal/min
	HeartRate       *uint8          `json:"heartRate"`       // bpm
	MET             *float64        `json:"met"`
	ElapsedTime     *uint16         `json:"elapsedTime"`   // s
	RemainingTime   *uint16         `json:"remainingTime"` // s
	Length          int             `json:"length"`
	Truncated       bool            `json:"truncated"`
}

// ParseIndoorBikeData parses an Indoor Bike Data packet, or returns nil when
// the packet is too short to hold the flags.
func ParseIndoorBikeData(data []byte) *IndoorBikeData {
	if len(data) < 2 {
		return nil
	}
	flags := binary.LittleEndian.Uint16(data)
	out := &IndoorBikeData{Flags: flags, Present: map[string]bool{}, Length: 2}
	o := 2
	u8 := func(p int) uint8 { return data[p] }
	u16 := func(p int) uint16 { return binary.LittleEndian.Uint16(data[p:]) }
	i16 := func(p int) int16 { return s16(binary.LittleEndian.Uint16(data[p:])) }
	take := func(name string, size int, set func(p int)) {
		if o+size > len(data) {
			return
		}
		set(o)
		out.Present[name] = true
		o += size
	}

	// Bit 0 is inverted: speed is present when the bit is clear.
	if flags&0x01 == 0 {
		take("speed", 2, func(p int) { v := float64(u16(p)) / 100; out.Speed = &v })
	}
	if flags&0x02 != 0 {
		take("avgSpeed", 2, func(p int) { v := float64(u16(p)) / 100; out.AvgSpeed = &v })
	}
	if flags&0x04 != 0 {
		take("cadence", 2, func(p int) { v := float64(u16(p)) / 2; out.Cadence = &v })
	}
	if flags&0x08 != 0 {
		take("avgCadence", 2, func(p int) { v := float64(u16(p)) / 2; out.AvgCadence = &v })
	}
	if flags&0x10 != 0 {
		take("distance", 3, func(p int) {
			v := uint32(u8(p)) | uint32(u8(p+1))<<8 | uint32(u8(p+2))<<16
			out.Distance = &v
		})
	}
	if flags&0x20 != 0 {
		take("resistance", 1, func(p int) { v := u8(p); out.Resistance = &v })
	}
	if flags&0x40 != 0 {
		take("power", 2, func(p int) { v := int(i16(p)); out.Power = &v })
	}
	if flags&0x80 != 0 {
		take("avgPower", 2, func(p int) { v := int(i16(p)); out.AvgPower = &v })
	}
	if flags&0x100 != 0 {
		// 0xFFFF (0xFF per minute) means the machine cannot calculate the value.
		take("energy", 2, func(p int) {
			if v := u16(p); v != 0xffff {
				out.Energy = &v
			}
		})
		take("energyPerHour", 2, func(p int) {
			if v := u16(p); v != 0xffff {
				out.EnergyPerHour = &v
			}
		})
		take("energyPerMinute", 1, func(p int) {
			if v := u8(p); v != 0xff {
				out.EnergyPerMinute = &v
			}
		})
	}
	if flags&0x200 != 0 {
		take("heartRate", 1, func(p int) { v := u8(p); out.HeartRate = &v })
	}
	if flags&0x400 != 0 {
		take("met", 1, func(p int) { v := float64(u8(p)) / 10; out.MET = &v })
	}
	if flags&0x800 != 0 {
		take("elapsedTime", 2, func(p int) { v := u16(p); out.ElapsedTime = &v })
	}
	if flags&0x1000 != 0 {
		take("remainingTime", 2, func(p int) { v := u16(p); out.RemainingTime = &v })
	}

	out.Length = o
	out.Truncated = o < len(data)
	return out
}

// DescribeIndoorBikeFlags names the fields present in an Indoor Bike Data
// packet, for the raw view. Speed is present when the more-data bit is clear.
func DescribeIndoorBikeFlags(flags uint16) []string {
	var names []string
	if flags&0x01 == 0 {
		names = append(names, "instantaneous speed")
	}
	for _, f := range indoorBikeFlags {
		if flags&(1<<f.bit) != 0 {
			names = append(names, f.name)
		}
	}
	return names
}

// HeartRateData is a parsed Heart Rate Measurement (0x2A37) packet.
type HeartRateData struct {
	Flags            uint8     `json:"flags"`
	HeartRate        int       `json:"heartRate"` // bpm
	ContactSupported bool      `json:"contactSupported"`
	Contact          *bool     `json:"contact"`
	EnergyExpended   *uint16   `json:"energyExpended"` // kcal
	RR               []float64 `json:"rr"`             // s
	Truncated        bool      `json:"truncated"`
}

// ParseHeartRate parses a Heart Rate Measurement packet.
func ParseHeartRate(data []byte) *HeartRateData {
	if len(data) < 2 {
		return nil
	}
	flags := data[0]
	out := &HeartRateData{
		Flags:            flags,
		ContactSupported: flags&0x04 != 0,
		RR:               []float64{},
	}
	o := 1
	if flags&0x01 != 0 {
		if o+2 > len(data) {
			return nil
		}
		out.HeartRate = int(binary.LittleEndian.Uint16(data[o:]))
		o += 2
	} else {
		out.HeartRate = int(data[o])
		o++
	}
	if out.ContactSupported {
		c := flags&0x02 != 0
		out.Contact = &c
	}
	if flags&0x08 != 0 && o+2 <= len(data) {
		v := binary.LittleEndian.Uint16(data[o:])
		out.EnergyExpended = &v
		o += 2
	}
	if flags&0x10 != 0 {
		for o+2 <= len(data) {
			out.RR = append(out.RR, float64(binary.LittleEndian.Uint16(data[o:]))/1024)
			o += 2
		}
	}
	out.Truncated = o < len(data)
	return out
}

// CSCData is a parsed CSC Measurement (0x2A5B) packet: cumulative
// revolutions and event times in 1/1024 s.
type CSCData struct {
	Flags     uint8   `json:"flags"`
	WheelRevs *uint32 `json:"wheelRevs"`
	WheelTime *uint16 `json:"wheelTime"`
	CrankRevs *uint16 `json:"crankRevs"`
	CrankTime *uint16 `json:"crankTime"`
}

// ParseCSC parses a CSC Measurement packet.
func ParseCSC(data []byte) *CSCData {
	if len(data) < 1 {
		return nil
	}
	flags := data[0]
	out := &CSCData{Flags: flags}
	o := 1
	if flags&0x01 != 0 {
		if o+6 > len(data) {
			return nil
		}
		w := binary.LittleEndian.Uint32(data[o:])
		t := binary.LittleEndian.Uint16(data[o+4:])
		out.WheelRevs = &w
		out.WheelTime = &t
		o += 6
	}
	if flags&0x02 != 0 {
		if o+4 > len(data) {
			return nil
		}
		r := binary.LittleEndian.Uint16(data[o:])
		t := binary.LittleEndian.Uint16(data[o+2:])
		out.CrankRevs = &r
		out.CrankTime = &t
	}
	return out
}

// CyclingPowerData is a parsed Cycling Power Measurement (0x2A63) packet.
// Only the flags and the instantaneous power are decoded; the optional
// fields are skipped by their declared sizes.
type CyclingPowerData struct {
	Flags     uint16 `json:"flags"`
	Power     int    `json:"power"` // W
	Length    int    `json:"length"`
	Truncated bool   `json:"truncated"`
}

// ParseCyclingPower parses a Cycling Power Measurement packet.
func ParseCyclingPower(data []byte) *CyclingPowerData {
	if len(data) < 4 {
		return nil
	}
	flags := binary.LittleEndian.Uint16(data)
	out := &CyclingPowerData{
		Flags:  flags,
		Power:  int(s16(binary.LittleEndian.Uint16(data[2:]))),
		Length: 4,
	}
	o := 4
	// Every further field is present only when its flag bit is set, in the
	// order of the specification; bits 13-15 carry no field.
	for _, f := range []struct {
		bit  uint16
		size int
	}{
		{0x0001, 1}, // pedal power balance
		{0x0004, 2}, // accumulated torque
		{0x0010, 6}, // wheel revolutions and event time
		{0x0020, 4}, // crank revolutions and event time
		{0x0040, 4}, // extreme force magnitudes
		{0x0080, 4}, // extreme torque magnitudes
		{0x0100, 3}, // extreme angles (two uint12)
		{0x0200, 2}, // top dead spot angle
		{0x0400, 2}, // bottom dead spot angle
		{0x0800, 2}, // accumulated energy
	} {
		if flags&f.bit != 0 {
			o += f.size
		}
	}
	out.Length = min(o, len(data))
	out.Truncated = o < len(data)
	return out
}

// CrankCadence derives cadence in rpm from two consecutive crank samples.
// Both counters wrap, so the difference is taken modulo their range. The
// second return value is false when either sample lacks crank data or no
// time passed.
func CrankCadence(prev, next *CSCData) (float64, bool) {
	if prev == nil || next == nil ||
		prev.CrankRevs == nil || next.CrankRevs == nil ||
		prev.CrankTime == nil || next.CrankTime == nil {
		return 0, false
	}
	revs := *next.CrankRevs - *prev.CrankRevs
	ticks := *next.CrankTime - *prev.CrankTime
	if ticks == 0 {
		return 0, false
	}
	return float64(revs) / (float64(ticks) / 1024) * 60, true
}

// Features is a parsed Fitness Machine Feature (0x2ACC) characteristic: two
// 32-bit bit fields named by MachineFeatures and TargetFeatures.
type Features struct {
	MachineRaw uint32          `json:"machineRaw"`
	TargetRaw  uint32          `json:"targetRaw"`
	Machine    map[string]bool `json:"machine"`
	Target     map[string]bool `json:"target"`
}

// ParseFeatures parses a Fitness Machine Feature characteristic. Short reads
// leave the missing bit field at zero.
func ParseFeatures(data []byte) *Features {
	var machineRaw, targetRaw uint32
	if len(data) >= 4 {
		machineRaw = binary.LittleEndian.Uint32(data)
	}
	if len(data) >= 8 {
		targetRaw = binary.LittleEndian.Uint32(data[4:])
	}
	return &Features{
		MachineRaw: machineRaw,
		TargetRaw:  targetRaw,
		Machine:    bits(machineRaw, MachineFeatures),
		Target:     bits(targetRaw, TargetFeatures),
	}
}

func bits(value uint32, names []string) map[string]bool {
	out := make(map[string]bool, len(names))
	for i, name := range names {
		out[name] = value&(1<<uint(i)) != 0
	}
	return out
}

// InclinationRange is the supported inclination range in percent.
type InclinationRange struct {
	Min float64 `json:"min"`
	Max float64 `json:"max"`
	Inc float64 `json:"inc"`
}

// ParseInclinationRange parses an Inclination Range (0x2AD5) characteristic.
func ParseInclinationRange(data []byte) *InclinationRange {
	if len(data) < 6 {
		return nil
	}
	return &InclinationRange{
		Min: float64(s16(binary.LittleEndian.Uint16(data))) / 10,
		Max: float64(s16(binary.LittleEndian.Uint16(data[2:]))) / 10,
		Inc: float64(binary.LittleEndian.Uint16(data[4:])) / 10,
	}
}

// PowerRange is the supported target power range in watts.
type PowerRange struct {
	Min int `json:"min"`
	Max int `json:"max"`
	Inc int `json:"inc"`
}

// ParsePowerRange parses a Power Range (0x2AD8) characteristic.
func ParsePowerRange(data []byte) *PowerRange {
	if len(data) < 6 {
		return nil
	}
	return &PowerRange{
		Min: int(s16(binary.LittleEndian.Uint16(data))),
		Max: int(s16(binary.LittleEndian.Uint16(data[2:]))),
		Inc: int(binary.LittleEndian.Uint16(data[4:])),
	}
}

// SpeedRange is the supported target speed range in km/h.
type SpeedRange struct {
	Min float64 `json:"min"`
	Max float64 `json:"max"`
	Inc float64 `json:"inc"`
}

// ParseSpeedRange parses a Speed Range (0x2AD4) characteristic.
func ParseSpeedRange(data []byte) *SpeedRange {
	if len(data) < 6 {
		return nil
	}
	return &SpeedRange{
		Min: float64(binary.LittleEndian.Uint16(data)) / 100,
		Max: float64(binary.LittleEndian.Uint16(data[2:])) / 100,
		Inc: float64(binary.LittleEndian.Uint16(data[4:])) / 100,
	}
}

// ResistanceRange is the supported resistance range in 0.1 units.
type ResistanceRange struct {
	Min int `json:"min"`
	Max int `json:"max"`
	Inc int `json:"inc"`
}

// ParseResistanceRange parses a Resistance Range (0x2AD6) characteristic.
func ParseResistanceRange(data []byte) *ResistanceRange {
	if len(data) < 3 {
		return nil
	}
	return &ResistanceRange{
		Min: int(data[0]),
		Max: int(data[1]),
		Inc: int(data[2]),
	}
}

// SimParams holds the indoor bike simulation parameters: wind speed in m/s,
// grade in percent, rolling resistance coefficient and wind resistance
// coefficient in kg/m.
type SimParams struct {
	WindSpeed float64 `json:"windSpeed"`
	Grade     float64 `json:"grade"`
	Crr       float64 `json:"crr"`
	Cw        float64 `json:"cw"`
}

// StatusParam is the optional parameter of a Fitness Machine Status packet.
// Only the fields of the decoded op code are set; the JSON tags mirror the
// JavaScript property names.
type StatusParam struct {
	Control       *uint8   `json:"control,omitempty"`
	ControlName   string   `json:"controlName,omitempty"`
	Speed         *float64 `json:"speed,omitempty"`
	Incline       *float64 `json:"incline,omitempty"`
	Resistance    *float64 `json:"resistance,omitempty"`
	Power         *int     `json:"power,omitempty"`
	HeartRate     *uint8   `json:"heartRate,omitempty"`
	WindSpeed     *float64 `json:"windSpeed,omitempty"`
	Grade         *float64 `json:"grade,omitempty"`
	Crr           *float64 `json:"crr,omitempty"`
	Cw            *float64 `json:"cw,omitempty"`
	SpinDown      *uint8   `json:"spinDown,omitempty"`
	SpinDownState string   `json:"spinDownState,omitempty"`
	Cadence       *float64 `json:"cadence,omitempty"`
	Raw           string   `json:"raw,omitempty"`
}

// Status is a parsed Fitness Machine Status (0x2ADA) packet: an op code and
// an optional parameter.
type Status struct {
	Op    uint8        `json:"op"`
	Name  string       `json:"name"`
	Param *StatusParam `json:"param"`
}

// ParseStatus parses a Fitness Machine Status packet.
func ParseStatus(data []byte) *Status {
	if len(data) < 1 {
		return nil
	}
	op := data[0]
	name, ok := StatusNames[op]
	if !ok {
		name = "unknown status"
	}
	out := &Status{Op: op, Name: name}
	rest := len(data) - 1
	u8 := func(p int) uint8 { return data[p] }
	u16 := func(p int) uint16 { return binary.LittleEndian.Uint16(data[p:]) }
	i16 := func(p int) int16 { return s16(binary.LittleEndian.Uint16(data[p:])) }
	var param *StatusParam
	switch op {
	case 0x02:
		if rest >= 1 {
			c := u8(1)
			controlName := "unknown"
			switch c {
			case 1:
				controlName = Stop
			case 2:
				controlName = Pause
			}
			param = &StatusParam{Control: &c, ControlName: controlName}
		}
	case 0x05:
		if rest >= 2 {
			v := float64(u16(1)) / 100
			param = &StatusParam{Speed: &v}
		}
	case 0x06:
		if rest >= 2 {
			v := float64(i16(1)) / 10
			param = &StatusParam{Incline: &v}
		}
	case 0x07:
		if rest >= 1 {
			v := float64(u8(1)) / 10
			param = &StatusParam{Resistance: &v}
		}
	case 0x08:
		if rest >= 2 {
			v := int(i16(1))
			param = &StatusParam{Power: &v}
		}
	case 0x09:
		if rest >= 1 {
			v := u8(1)
			param = &StatusParam{HeartRate: &v}
		}
	case 0x12:
		if rest >= 6 {
			param = &StatusParam{
				WindSpeed: float64p(float64(i16(1)) / 1000),
				Grade:     float64p(float64(i16(3)) / 100),
				Crr:       float64p(float64(u8(5)) / 10000),
				Cw:        float64p(float64(u8(6)) / 100),
			}
		}
	case 0x14:
		if rest >= 1 {
			value := u8(1)
			state, ok := SpinDownStates[value]
			if !ok {
				state = "unknown"
			}
			param = &StatusParam{SpinDown: &value, SpinDownState: state}
		}
	case 0x15:
		if rest >= 2 {
			v := float64(u16(1)) / 2
			param = &StatusParam{Cadence: &v}
		}
	default:
		if rest > 0 {
			param = &StatusParam{Raw: Hex(data, 1)}
		}
	}
	out.Param = param
	return out
}

func float64p(v float64) *float64 { return &v }

// TrainingStatus is a parsed Training Status (0x2AD3) packet: flags, a status
// byte and an optional string.
type TrainingStatus struct {
	Flags  uint8   `json:"flags"`
	Status uint8   `json:"status"`
	Name   string  `json:"name"`
	String *string `json:"string"`
}

// ParseTrainingStatus parses a Training Status packet.
func ParseTrainingStatus(data []byte) *TrainingStatus {
	if len(data) < 2 {
		return nil
	}
	flags := data[0]
	status := data[1]
	name := "reserved"
	if int(status) < len(TrainingStatusNames) {
		name = TrainingStatusNames[status]
	}
	out := &TrainingStatus{Flags: flags, Status: status, Name: name}
	if flags&0x01 != 0 && len(data) > 2 {
		rest := data[2:]
		if end := bytes.IndexByte(rest, 0); end >= 0 {
			rest = rest[:end] //nolint:gosec // IndexByte returns an index within rest.
		}
		s := string(rest)
		out.String = &s
	}
	return out
}

// ControlResponse is a parsed control point indication: 0x80, the request op
// code and the result code.
type ControlResponse struct {
	RequestOp   uint8  `json:"requestOp"`
	RequestName string `json:"requestName"`
	Result      uint8  `json:"result"`
	ResultName  string `json:"resultName"`
	OK          bool   `json:"ok"`
}

// ParseControlResponse parses a control point indication, or returns nil when
// the packet is not a response.
func ParseControlResponse(data []byte) *ControlResponse {
	if len(data) < 3 || data[0] != OpResponse {
		return nil
	}
	requestName, ok := OpcodeNames[data[1]]
	if !ok {
		requestName = "unknown"
	}
	resultName, ok := ResultNames[data[2]]
	if !ok {
		resultName = "unknown result"
	}
	return &ControlResponse{
		RequestOp:   data[1],
		RequestName: requestName,
		Result:      data[2],
		ResultName:  resultName,
		OK:          data[2] == ResultSuccess,
	}
}

// clampInt rounds like JavaScript's Math.round (halves toward +Infinity) and
// clamps to [lo, hi]; NaN and infinities become lo, as in ftms.js.
func clampInt(v float64, lo, hi int) int {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return lo
	}
	if v <= float64(lo) {
		return lo
	}
	if v >= float64(hi) {
		return hi
	}
	return int(math.Floor(v + 0.5))
}

func putInt16(bytes []byte, offset int, v float64) {
	n := clampInt(v, -32768, 32767)
	bytes[offset] = byte(n)        //nolint:gosec // Two's complement byte extraction.
	bytes[offset+1] = byte(n >> 8) //nolint:gosec // Two's complement byte extraction.
}

// RequestControl builds a Request Control (0x00) packet.
func RequestControl() []byte {
	return []byte{OpRequestControl}
}

// Reset builds a Reset (0x01) packet.
func Reset() []byte {
	return []byte{OpReset}
}

// StartResume builds a Start or Resume (0x07) packet.
func StartResume() []byte {
	return []byte{OpStartResume}
}

// StopPause builds a Stop or Pause (0x08) packet; kind is Stop or Pause.
func StopPause(kind string) []byte {
	b := []byte{OpStopPause, 0x02}
	if kind == Stop {
		b[1] = 0x01
	}
	return b
}

// SetTargetPower builds a Set Target Power (0x05) packet for watts.
func SetTargetPower(watts float64) []byte {
	b := make([]byte, 3)
	b[0] = OpSetTargetPower
	putInt16(b, 1, watts)
	return b
}

// SpinDown builds a Spin Down Control (0x13) packet: a request, or a cancel
// when cancel is true. The result arrives on Fitness Machine Status 0x14.
func SpinDown(cancel bool) []byte {
	if cancel {
		return []byte{OpSpinDown, 0x02}
	}
	return []byte{OpSpinDown, 0x01}
}

// SetTargetResistance builds a Set Target Resistance (0x04) packet; level is
// unitless, 0 to 25.5 in steps of 0.1.
func SetTargetResistance(level float64) []byte {
	//nolint:gosec // clampInt bounds the level to 0-255.
	return []byte{OpSetTargetResistance, byte(clampInt(level*10, 0, 255))}
}

// SetSimulationParameters builds a Set Indoor Bike Simulation Parameters
// (0x11) packet: wind speed in m/s, grade in percent, rolling resistance
// coefficient and wind resistance coefficient in kg/m.
func SetSimulationParameters(windSpeed, grade, crr, cw float64) []byte {
	b := make([]byte, 7)
	b[0] = OpSetSimParams
	putInt16(b, 1, windSpeed*1000)
	putInt16(b, 3, grade*100)
	b[5] = byte(clampInt(crr*10000, 0, 255)) //nolint:gosec // clampInt bounds the value to 0-255.
	b[6] = byte(clampInt(cw*100, 0, 255))    //nolint:gosec // clampInt bounds the value to 0-255.
	return b
}

// Hex dumps a packet as lowercase hex bytes separated by spaces, starting at
// offset from, for the raw view.
func Hex(data []byte, from int) string {
	if from < 0 {
		from = 0
	}
	if from >= len(data) {
		return ""
	}
	parts := make([]string, 0, len(data)-from)
	for _, b := range data[from:] {
		parts = append(parts, fmt.Sprintf("%02x", b))
	}
	return strings.Join(parts, " ")
}
