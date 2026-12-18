// Package fit writes Garmin FIT activity files using only the standard
// library. It covers the handful of message types a recorded ride needs:
// file_id, record, event, lap, session and activity.
package fit

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
)

// EpochUnix is the Unix time of the FIT epoch, 1989-12-31T00:00:00Z.
// FIT timestamps are seconds since then.
const EpochUnix = 631065600

const (
	headerSize      = 14
	protocolVersion = 0x10 // 1.0
	profileVersion  = 2140 // 21.40
)

// Base types as defined by the FIT SDK.
const (
	baseEnum    uint8 = 0x00
	baseUint8   uint8 = 0x02
	baseSint16  uint8 = 0x83
	baseUint16  uint8 = 0x84
	baseSint32  uint8 = 0x85
	baseUint32  uint8 = 0x86
	baseUint32z uint8 = 0x8C
)

// Invalid markers. A field that has no value is written with these so the
// whole file can share one record definition.
const (
	InvalidUint8  uint8  = 0xFF
	InvalidUint16 uint16 = 0xFFFF
	InvalidUint32 uint32 = 0xFFFFFFFF
)

// Global message numbers.
const (
	mesgFileID   uint16 = 0
	mesgSession  uint16 = 18
	mesgLap      uint16 = 19
	mesgRecord   uint16 = 20
	mesgEvent    uint16 = 21
	mesgActivity uint16 = 34
)

// Local message types. Every message type gets its own definition.
const (
	localFileID uint8 = iota
	localRecord
	localEvent
	localLap
	localSession
	localActivity
)

// File type and manufacturer.
const (
	FileActivity            uint8  = 4
	ManufacturerDevelopment uint16 = 255
)

// Sport and sub-sport. SubSportVirtualActivity is what makes an upload
// a virtual ride on Strava; indoor cycling hides the map.
const (
	SportCycling            uint8 = 2
	SubSportIndoorCycling   uint8 = 6
	SubSportVirtualActivity uint8 = 58
)

// Event and event_type values.
const (
	EventTimer    uint8 = 0
	EventSession  uint8 = 8
	EventLap      uint8 = 9
	EventActivity uint8 = 26

	EventTypeStart uint8 = 0
	EventTypeStop  uint8 = 1
)

// Activity type and session trigger.
const (
	ActivityTypeManual        uint8 = 0
	SessionTriggerActivityEnd uint8 = 0
)

// Field numbers follow the FIT profile of the Garmin FIT SDK. The lap and
// session messages look alike but number their statistics differently:
// lap has avg_speed at 13 and sport at 25, session has them at 14 and 5.
type field struct {
	num      uint8
	size     uint8
	baseType uint8
}

type mesgDef struct {
	global uint16
	fields []field
}

var (
	defFileID = mesgDef{mesgFileID, []field{
		{0, 1, baseEnum},    // type
		{1, 2, baseUint16},  // manufacturer
		{2, 2, baseUint16},  // product
		{3, 4, baseUint32z}, // serial_number
		{4, 4, baseUint32},  // time_created
	}}

	defRecord = mesgDef{mesgRecord, []field{
		{253, 4, baseUint32}, // timestamp
		{0, 4, baseSint32},   // position_lat (semicircles)
		{1, 4, baseSint32},   // position_long (semicircles)
		{2, 2, baseUint16},   // altitude (scale 5, offset 500)
		{3, 1, baseUint8},    // heart_rate
		{4, 1, baseUint8},    // cadence
		{5, 4, baseUint32},   // distance (scale 100)
		{6, 2, baseUint16},   // speed (scale 1000)
		{7, 2, baseUint16},   // power
		{9, 2, baseSint16},   // grade (scale 100)
	}}

	defEvent = mesgDef{mesgEvent, []field{
		{253, 4, baseUint32}, // timestamp
		{0, 1, baseEnum},     // event
		{1, 1, baseEnum},     // event_type
		{4, 1, baseUint8},    // event_group
	}}

	defLap = mesgDef{mesgLap, []field{
		{254, 2, baseUint16}, // message_index
		{253, 4, baseUint32}, // timestamp
		{2, 4, baseUint32},   // start_time
		{7, 4, baseUint32},   // total_elapsed_time (ms)
		{8, 4, baseUint32},   // total_timer_time (ms)
		{9, 4, baseUint32},   // total_distance (cm)
		{11, 2, baseUint16},  // total_calories
		{13, 2, baseUint16},  // avg_speed (mm/s)
		{14, 2, baseUint16},  // max_speed (mm/s)
		{15, 1, baseUint8},   // avg_heart_rate
		{16, 1, baseUint8},   // max_heart_rate
		{17, 1, baseUint8},   // avg_cadence
		{18, 1, baseUint8},   // max_cadence
		{19, 2, baseUint16},  // avg_power
		{20, 2, baseUint16},  // max_power
		{21, 2, baseUint16},  // total_ascent (m)
		{22, 2, baseUint16},  // total_descent (m)
		{0, 1, baseEnum},     // event
		{1, 1, baseEnum},     // event_type
		{25, 1, baseEnum},    // sport
	}}

	defSession = mesgDef{mesgSession, []field{
		{254, 2, baseUint16}, // message_index
		{253, 4, baseUint32}, // timestamp
		{2, 4, baseUint32},   // start_time
		{7, 4, baseUint32},   // total_elapsed_time (ms)
		{8, 4, baseUint32},   // total_timer_time (ms)
		{9, 4, baseUint32},   // total_distance (cm)
		{11, 2, baseUint16},  // total_calories
		{14, 2, baseUint16},  // avg_speed (mm/s)
		{15, 2, baseUint16},  // max_speed (mm/s)
		{16, 1, baseUint8},   // avg_heart_rate
		{17, 1, baseUint8},   // max_heart_rate
		{18, 1, baseUint8},   // avg_cadence
		{19, 1, baseUint8},   // max_cadence
		{20, 2, baseUint16},  // avg_power
		{21, 2, baseUint16},  // max_power
		{22, 2, baseUint16},  // total_ascent (m)
		{23, 2, baseUint16},  // total_descent (m)
		{25, 2, baseUint16},  // first_lap_index
		{26, 2, baseUint16},  // num_laps
		{0, 1, baseEnum},     // event
		{1, 1, baseEnum},     // event_type
		{5, 1, baseEnum},     // sport
		{6, 1, baseEnum},     // sub_sport
		{28, 1, baseEnum},    // trigger
	}}

	defActivity = mesgDef{mesgActivity, []field{
		{253, 4, baseUint32}, // timestamp
		{0, 4, baseUint32},   // total_timer_time (ms)
		{1, 2, baseUint16},   // num_sessions
		{2, 1, baseEnum},     // type
		{3, 1, baseEnum},     // event
		{4, 1, baseEnum},     // event_type
		{5, 4, baseUint32},   // local_timestamp
	}}
)

// Encoder builds a FIT file in memory.
type Encoder struct {
	buf     bytes.Buffer
	defined [16]bool
}

// New returns an empty encoder.
func New() *Encoder { return &Encoder{} }

// value is a field value in its encoded form, ready to be written
// little-endian using the size from the field definition.
type value uint32

func u8(v uint8) value    { return value(v) }
func u16(v uint16) value  { return value(v) }
func i16(v int16) value   { return value(uint16(v)) } //nolint:gosec // Fixed-width FIT encoding keeps the raw bits.
func u32(v uint32) value  { return value(v) }
func i32(v int32) value   { return value(uint32(v)) } //nolint:gosec // Fixed-width FIT encoding keeps the raw bits.
func u32z(v uint32) value { return value(v) }

func (e *Encoder) define(local uint8, d mesgDef) {
	if e.defined[local] {
		return
	}
	e.defined[local] = true
	e.buf.WriteByte(0x40 | local) // definition message, no developer data
	e.buf.WriteByte(0)            // reserved
	e.buf.WriteByte(0)            // little-endian
	var g [2]byte
	binary.LittleEndian.PutUint16(g[:], d.global)
	e.buf.Write(g[:])
	e.buf.WriteByte(byte(len(d.fields))) //nolint:gosec // A FIT definition holds at most 255 fields.
	for _, f := range d.fields {
		e.buf.WriteByte(f.num)
		e.buf.WriteByte(f.size)
		e.buf.WriteByte(f.baseType)
	}
}

func (e *Encoder) data(local uint8, d mesgDef, vals ...value) {
	if len(vals) != len(d.fields) {
		panic(fmt.Sprintf("fit: message %d needs %d values, got %d", d.global, len(d.fields), len(vals)))
	}
	e.buf.WriteByte(local) // data message, no developer data
	for i, v := range vals {
		for s := uint8(0); s < d.fields[i].size; s++ {
			e.buf.WriteByte(byte(v >> (8 * s))) //nolint:gosec // Truncation is the little-endian byte extraction.
		}
	}
}

// FileID identifies the file.
type FileID struct {
	Type         uint8
	Manufacturer uint16
	Product      uint16
	Serial       uint32
	TimeCreated  uint32
}

// WriteFileID writes the file_id message. It must come first.
func (e *Encoder) WriteFileID(f FileID) {
	e.define(localFileID, defFileID)
	e.data(localFileID, defFileID,
		u8(f.Type), u16(f.Manufacturer), u16(f.Product), u32z(f.Serial), u32(f.TimeCreated))
}

// Record is one sample of the ride. Nil fields are written as invalid.
type Record struct {
	Timestamp uint32
	Lat       *float64 // degrees
	Lon       *float64 // degrees
	Altitude  *float64 // metres
	HeartRate *uint8
	Cadence   *uint8
	Distance  *float64 // metres
	Speed     *float64 // metres per second
	Power     *uint16
	Grade     *float64 // percent
}

// WriteRecord writes a record message.
func (e *Encoder) WriteRecord(r Record) {
	e.define(localRecord, defRecord)
	e.data(localRecord, defRecord,
		u32(r.Timestamp),
		semicircles(r.Lat),
		semicircles(r.Lon),
		altitude(r.Altitude),
		u8ptr(r.HeartRate, InvalidUint8),
		u8ptr(r.Cadence, InvalidUint8),
		scaled(r.Distance, 100, math.MaxUint32),
		scaled(r.Speed, 1000, math.MaxUint16),
		u16ptr(r.Power, InvalidUint16),
		grade(r.Grade),
	)
}

// Event marks a change such as the timer starting or stopping.
type Event struct {
	Timestamp uint32
	Event     uint8
	EventType uint8
}

// WriteEvent writes an event message.
func (e *Encoder) WriteEvent(ev Event) {
	e.define(localEvent, defEvent)
	e.data(localEvent, defEvent, u32(ev.Timestamp), u8(ev.Event), u8(ev.EventType), u8(0))
}

// LapStats holds the totals shared by lap and session messages.
type LapStats struct {
	MessageIndex uint16
	Timestamp    uint32
	StartTime    uint32
	ElapsedMS    uint32
	TimerMS      uint32
	Distance     *float64 // metres
	Calories     *uint16
	AvgSpeed     *float64 // metres per second
	MaxSpeed     *float64
	AvgHR        *uint8
	MaxHR        *uint8
	AvgCadence   *uint8
	MaxCadence   *uint8
	AvgPower     *uint16
	MaxPower     *uint16
	Ascent       *uint16 // metres
	Descent      *uint16
}

// values returns the fields lap and session number the same way.
func (l LapStats) values() []value {
	return []value{
		u16(l.MessageIndex),
		u32(l.Timestamp),
		u32(l.StartTime),
		u32(l.ElapsedMS),
		u32(l.TimerMS),
		scaled(l.Distance, 100, math.MaxUint32),
		u16ptr(l.Calories, InvalidUint16),
	}
}

// stats returns the averages and totals. The lap message numbers these
// fields one lower than the session message, so they are kept apart.
func (l LapStats) stats() []value {
	return []value{
		scaled(l.AvgSpeed, 1000, math.MaxUint16),
		scaled(l.MaxSpeed, 1000, math.MaxUint16),
		u8ptr(l.AvgHR, InvalidUint8),
		u8ptr(l.MaxHR, InvalidUint8),
		u8ptr(l.AvgCadence, InvalidUint8),
		u8ptr(l.MaxCadence, InvalidUint8),
		u16ptr(l.AvgPower, InvalidUint16),
		u16ptr(l.MaxPower, InvalidUint16),
		u16ptr(l.Ascent, InvalidUint16),
		u16ptr(l.Descent, InvalidUint16),
	}
}

// WriteLap writes a lap message.
func (e *Encoder) WriteLap(l LapStats) {
	e.define(localLap, defLap)
	vals := append(l.values(), l.stats()...)
	vals = append(vals, u8(EventLap), u8(EventTypeStop), u8(SportCycling))
	e.data(localLap, defLap, vals...)
}

// Session is the summary of the whole ride.
type Session struct {
	LapStats
	NumLaps       uint16
	FirstLapIndex uint16
	// SubSport must be SubSportIndoorCycling or SubSportVirtualActivity.
	// Zero is FIT "generic", which is rejected rather than written.
	SubSport uint8
}

// WriteSession writes a session message.
func (e *Encoder) WriteSession(s Session) {
	if s.SubSport == 0 {
		panic("fit: session needs a sub-sport")
	}
	e.define(localSession, defSession)
	vals := append(s.values(), s.stats()...)
	vals = append(vals,
		u16(s.FirstLapIndex),
		u16(s.NumLaps),
		u8(EventSession), u8(EventTypeStop),
		u8(SportCycling), u8(s.SubSport),
		u8(SessionTriggerActivityEnd),
	)
	e.data(localSession, defSession, vals...)
}

// Activity closes the file.
type Activity struct {
	Timestamp      uint32
	TimerMS        uint32
	NumSessions    uint16
	Type           uint8
	LocalTimestamp uint32
}

// WriteActivity writes the activity message.
func (e *Encoder) WriteActivity(a Activity) {
	e.define(localActivity, defActivity)
	e.data(localActivity, defActivity,
		u32(a.Timestamp),
		u32(a.TimerMS),
		u16(a.NumSessions),
		u8(a.Type),
		u8(EventActivity),
		u8(EventTypeStop),
		u32(a.LocalTimestamp),
	)
}

// Bytes returns the complete file: header, data records and CRC.
func (e *Encoder) Bytes() []byte {
	data := e.buf.Bytes()
	out := make([]byte, 0, headerSize+len(data)+2)

	var hdr [headerSize]byte
	hdr[0] = headerSize
	hdr[1] = protocolVersion
	binary.LittleEndian.PutUint16(hdr[2:], profileVersion)
	binary.LittleEndian.PutUint32(hdr[4:], uint32(len(data))) //nolint:gosec // The FIT header has a 32-bit data size.
	copy(hdr[8:], ".FIT")
	binary.LittleEndian.PutUint16(hdr[12:], CRC(hdr[:12]))
	out = append(out, hdr[:]...)
	out = append(out, data...)

	crc := CRC(out)
	out = append(out, byte(crc), byte(crc>>8)) //nolint:gosec // CRC-16 is split into its two low bytes.
	return out
}

var crcTable = [16]uint16{
	0x0000, 0xCC01, 0xD801, 0x1400, 0xF001, 0x3C00, 0x2800, 0xE401,
	0xA001, 0x6C00, 0x7800, 0xB401, 0x5000, 0x9C01, 0x8801, 0x4400,
}

// CRC computes the FIT CRC-16 of b.
func CRC(b []byte) uint16 {
	var crc uint16
	for _, c := range b {
		tmp := crcTable[crc&0xF]
		crc = (crc >> 4) & 0x0FFF
		crc ^= tmp ^ crcTable[c&0xF]

		tmp = crcTable[crc&0xF]
		crc = (crc >> 4) & 0x0FFF
		crc ^= tmp ^ crcTable[(c>>4)&0xF]
	}
	return crc
}

// Timestamp converts a Unix time in seconds to a FIT timestamp.
func Timestamp(unix int64) uint32 {
	if unix < EpochUnix {
		return 0
	}
	return uint32(unix - EpochUnix) //nolint:gosec // FIT timestamps are 32-bit seconds since the FIT epoch.
}

func u8ptr(p *uint8, invalid uint8) value {
	if p == nil {
		return u8(invalid)
	}
	return u8(*p)
}

func u16ptr(p *uint16, invalid uint16) value {
	if p == nil {
		return u16(invalid)
	}
	return u16(*p)
}

func finite(p *float64) bool {
	return p != nil && !math.IsNaN(*p) && !math.IsInf(*p, 0)
}

// semicircles converts degrees to the FIT position unit.
func semicircles(deg *float64) value {
	if !finite(deg) {
		return i32(math.MaxInt32)
	}
	v := math.Round(*deg * (1 << 31) / 180)
	// MaxInt32 is the FIT invalid marker, so a valid 180° must stop one short
	// of it; MinInt32 (=-180°) is a real value and stays as is.
	if v > math.MaxInt32-1 {
		v = math.MaxInt32 - 1
	} else if v < math.MinInt32 {
		v = math.MinInt32
	}
	return i32(int32(v))
}

// altitude applies the scale 5 / offset 500 encoding.
func altitude(m *float64) value {
	if !finite(m) {
		return u16(InvalidUint16)
	}
	v := math.Round((*m + 500) * 5)
	if v < 0 {
		v = 0
	} else if v > math.MaxUint16-1 {
		v = math.MaxUint16 - 1
	}
	return u16(uint16(v))
}

// scaled multiplies by factor and clamps to max, keeping max itself free
// as the invalid marker.
func scaled(v *float64, factor float64, max uint32) value {
	if !finite(v) {
		return u32(max)
	}
	x := math.Round(*v * factor)
	if x < 0 {
		x = 0
	} else if x > float64(max-1) {
		x = float64(max - 1)
	}
	return u32(uint32(x))
}

func grade(pct *float64) value {
	if !finite(pct) {
		return i16(math.MaxInt16)
	}
	v := math.Round(*pct * 100)
	if v > math.MaxInt16 {
		v = math.MaxInt16
	} else if v < math.MinInt16 {
		v = math.MinInt16
	}
	return i16(int16(v))
}
