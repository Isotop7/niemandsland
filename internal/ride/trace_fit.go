package ride

import (
	"encoding/binary"
	"fmt"
	"sort"

	"niemandsland/internal/fit"
)

const (
	fitRecordGlobal   uint16 = 20
	fitLapGlobal      uint16 = 19
	fitTimestampField uint8  = 253
	fitInvalidGrade   uint16 = 0x7FFF
	fitMaxInt16       uint16 = 0x7FFF
)

type fitFieldDef struct {
	num, size uint8
}

type fitMsgDef struct {
	global uint16
	fields []fitFieldDef
}

type fitIntSeries struct {
	vals []int16
	has  bool
}

func (s *fitIntSeries) add(i int, v int16, ok bool) {
	if !ok && !s.has {
		return
	}
	if !s.has {
		s.vals = missingInts(i)
		s.has = true
	}
	if !ok {
		v = MissingInt
	}
	s.vals = append(s.vals, v)
}

type fitFloatSeries struct {
	vals []float32
	has  bool
}

func (s *fitFloatSeries) add(i int, v float32, ok bool) {
	if !ok && !s.has {
		return
	}
	if !s.has {
		s.vals = missingFloats(i)
		s.has = true
	}
	if !ok {
		v = MissingFloat
	}
	s.vals = append(s.vals, v)
}

// TraceFromFIT rebuilds a ride's trace from its FIT records. It is the
// fallback for rides saved before the trace sidecar existed, so old rides
// keep their detail chart instead of reporting that no trace was recorded.
func TraceFromFIT(data []byte) (*Trace, error) {
	if len(data) < 14 {
		return nil, fmt.Errorf("FIT file is too short")
	}
	headerSize := int(data[0])
	if headerSize != 12 && headerSize != 14 {
		return nil, fmt.Errorf("unsupported FIT header size %d", headerSize)
	}
	if len(data) < headerSize+2 || string(data[8:12]) != ".FIT" {
		return nil, fmt.Errorf("not a FIT file")
	}
	dataSize := binary.LittleEndian.Uint32(data[4:8])
	end64 := int64(headerSize) + int64(dataSize)
	if end64 < int64(headerSize) || end64+2 > int64(len(data)) {
		return nil, fmt.Errorf("FIT file is truncated")
	}
	end := int(end64)
	if end+2 != len(data) {
		return nil, fmt.Errorf("FIT file has trailing data")
	}
	if got, want := binary.LittleEndian.Uint16(data[end:end+2]), fit.CRC(data[:end]); got != want {
		return nil, fmt.Errorf("FIT file has a bad CRC")
	}
	if headerSize == 14 {
		if got := binary.LittleEndian.Uint16(data[12:14]); got != 0 && got != fit.CRC(data[:12]) {
			return nil, fmt.Errorf("FIT header has a bad CRC")
		}
	}

	defs := map[uint8]fitMsgDef{}
	var ts []int64
	var laps []int64
	var power, hr, cadence fitIntSeries
	var speed, grade fitFloatSeries
	pos := headerSize
	for pos < end {
		hdr := data[pos]
		pos++
		if hdr&0x80 != 0 {
			return nil, fmt.Errorf("compressed FIT timestamp headers are not supported")
		}
		if hdr&0x20 != 0 {
			return nil, fmt.Errorf("FIT developer data is not supported")
		}
		local := hdr & 0x0F
		if hdr&0x40 != 0 {
			if pos+5 > end {
				return nil, fmt.Errorf("truncated FIT definition")
			}
			if data[pos] != 0 || data[pos+1] != 0 {
				return nil, fmt.Errorf("unsupported FIT definition encoding")
			}
			d := fitMsgDef{global: binary.LittleEndian.Uint16(data[pos+2 : pos+4])}
			n := int(data[pos+4])
			pos += 5
			if pos+3*n > end {
				return nil, fmt.Errorf("truncated FIT field definitions")
			}
			d.fields = make([]fitFieldDef, n)
			for i := range d.fields {
				d.fields[i] = fitFieldDef{num: data[pos], size: data[pos+1]}
				pos += 3
			}
			defs[local] = d
			continue
		}
		d, ok := defs[local]
		if !ok {
			return nil, fmt.Errorf("FIT data for undefined local type %d", local)
		}
		total := 0
		for _, f := range d.fields {
			total += int(f.size)
		}
		if pos+total > end {
			return nil, fmt.Errorf("truncated FIT data message")
		}
		if d.global == fitRecordGlobal {
			appendFITRecord(data[pos:pos+total], d.fields, &ts, &power, &hr, &cadence, &speed, &grade)
		}
		if d.global == fitLapGlobal && len(laps) <= MaxLaps {
			if stamp, ok := fitUint32(data[pos:pos+total], d.fields, fitTimestampField); ok {
				laps = append(laps, (int64(stamp)+fit.EpochUnix)*1000)
			}
		}
		pos += total
	}
	if len(ts) == 0 {
		return nil, fmt.Errorf("FIT file has no records")
	}
	tr := &Trace{TS: ts}
	// The last lap message closes the ride; the ones before it are the lap
	// marks. FIT stores whole seconds, so a mark lands inside the ride's
	// sample span and the chart projects it to the nearest record.
	if len(laps) > 1 {
		sort.Slice(laps, func(i, j int) bool { return laps[i] < laps[j] })
		marks := make([]int64, 0, len(laps)-1)
		for _, ms := range laps[:len(laps)-1] {
			if ms > ts[0] && ms < ts[len(ts)-1] {
				marks = append(marks, ms)
			}
		}
		if len(marks) > 0 {
			tr.Laps = marks
		}
	}
	if power.has {
		tr.Power = power.vals
	}
	if hr.has {
		tr.HR = hr.vals
	}
	if cadence.has {
		tr.Cadence = cadence.vals
	}
	if speed.has {
		tr.Speed = speed.vals
	}
	if grade.has {
		tr.Grade = grade.vals
	}
	return tr, nil
}

func appendFITRecord(raw []byte, fields []fitFieldDef, ts *[]int64,
	power, hr, cadence *fitIntSeries, speed, grade *fitFloatSeries) {
	stamp, ok := fitUint32(raw, fields, fitTimestampField)
	if !ok {
		return
	}
	*ts = append(*ts, (int64(stamp)+fit.EpochUnix)*1000)
	i := len(*ts) - 1

	var powerVal int16
	powerOK := false
	if b, ok := fitField(raw, fields, 7); ok && len(b) == 2 {
		rawPower := binary.LittleEndian.Uint16(b)
		if rawPower != fit.InvalidUint16 && rawPower <= fitMaxInt16 {
			powerVal = int16(rawPower) //nolint:gosec // Guarded by rawPower <= 0x7FFF.
			powerOK = true
		}
	}
	power.add(i, powerVal, powerOK)

	hrVal, hrOK := fitByte(raw, fields, 3)
	hr.add(i, hrVal, hrOK)

	cadenceVal, cadenceOK := fitByte(raw, fields, 4)
	cadence.add(i, cadenceVal, cadenceOK)

	var speedVal float32
	speedOK := false
	if b, ok := fitField(raw, fields, 6); ok && len(b) == 2 {
		rawSpeed := binary.LittleEndian.Uint16(b)
		if rawSpeed != fit.InvalidUint16 {
			speedVal = float32(rawSpeed) / 1000
			speedOK = true
		}
	}
	speed.add(i, speedVal, speedOK)

	var gradeVal float32
	gradeOK := false
	if b, ok := fitField(raw, fields, 9); ok && len(b) == 2 {
		rawGrade := binary.LittleEndian.Uint16(b)
		if rawGrade != fitInvalidGrade {
			gradeVal = float32(int16(rawGrade)) / 100 //nolint:gosec // FIT grade is a signed 16-bit field.
			gradeOK = true
		}
	}
	grade.add(i, gradeVal, gradeOK)
}

func fitField(raw []byte, fields []fitFieldDef, num uint8) ([]byte, bool) {
	off := 0
	for _, f := range fields {
		end := off + int(f.size)
		if f.num == num {
			return raw[off:end], true
		}
		off = end
	}
	return nil, false
}

func fitUint32(raw []byte, fields []fitFieldDef, num uint8) (uint32, bool) {
	b, ok := fitField(raw, fields, num)
	if !ok || len(b) != 4 {
		return 0, false
	}
	return binary.LittleEndian.Uint32(b), true
}

func fitByte(raw []byte, fields []fitFieldDef, num uint8) (int16, bool) {
	b, ok := fitField(raw, fields, num)
	if !ok || len(b) != 1 || b[0] == fit.InvalidUint8 {
		return 0, false
	}
	return int16(b[0]), true
}
