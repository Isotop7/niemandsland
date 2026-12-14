// Package fittest provides a minimal FIT reader used by tests to check
// the files the encoder writes. It validates the header and both CRCs
// with its own bit-by-bit CRC, independent of the encoder's lookup table.
package fittest

import (
	"encoding/binary"
	"testing"
)

// Msg is one parsed record: either a definition or a data message.
type Msg struct {
	Local  uint8
	IsDef  bool
	Global uint16
	Fields map[uint8][]byte
}

type field struct {
	num      uint8
	size     uint8
	baseType uint8
}

type mesgDef struct {
	global uint16
	fields []field
}

// CRC is the definition of the FIT CRC: reflected CRC-16 with polynomial
// 0xA001 and a zero initial value, computed bit by bit.
func CRC(b []byte) uint16 {
	var v uint16
	for _, c := range b {
		v ^= uint16(c)
		for i := 0; i < 8; i++ {
			if v&1 != 0 {
				v = (v >> 1) ^ 0xA001
			} else {
				v >>= 1
			}
		}
	}
	return v
}

// Parse reads a complete FIT file.
func Parse(t testing.TB, b []byte) []Msg {
	t.Helper()
	const headerSize = 14
	if len(b) < headerSize+2 {
		t.Fatalf("file too short: %d bytes", len(b))
	}
	if b[0] != headerSize {
		t.Fatalf("header size = %d, want %d", b[0], headerSize)
	}
	if got := binary.LittleEndian.Uint16(b[12:]); got != CRC(b[:12]) {
		t.Errorf("header CRC = %#04x, want %#04x", got, CRC(b[:12]))
	}
	dataSize := binary.LittleEndian.Uint32(b[4:])
	if int(dataSize) != len(b)-headerSize-2 {
		t.Fatalf("data size = %d, file carries %d bytes", dataSize, len(b)-headerSize-2)
	}
	if string(b[8:12]) != ".FIT" {
		t.Fatalf("magic = %q", b[8:12])
	}
	if got := binary.LittleEndian.Uint16(b[len(b)-2:]); got != CRC(b[:len(b)-2]) {
		t.Errorf("file CRC = %#04x, want %#04x", got, CRC(b[:len(b)-2]))
	}

	var msgs []Msg
	defs := map[uint8]mesgDef{}
	pos := headerSize
	end := headerSize + int(dataSize)
	for pos < end {
		hdr := b[pos]
		pos++
		local := hdr & 0x0F
		if hdr&0x80 != 0 {
			t.Fatalf("compressed timestamp headers are not written")
		}
		if hdr&0x20 != 0 {
			t.Fatalf("developer data is not written")
		}
		if hdr&0x40 != 0 {
			if pos+5 > end {
				t.Fatalf("truncated definition")
			}
			if b[pos] != 0 || b[pos+1] != 0 {
				t.Fatalf("definition must be reserved=0, little-endian")
			}
			d := mesgDef{global: binary.LittleEndian.Uint16(b[pos+2:])}
			n := int(b[pos+4])
			pos += 5
			if pos+3*n > end {
				t.Fatalf("truncated field definitions")
			}
			for i := 0; i < n; i++ {
				d.fields = append(d.fields, field{b[pos], b[pos+1], b[pos+2]})
				pos += 3
			}
			defs[local] = d
			msgs = append(msgs, Msg{Local: local, IsDef: true, Global: d.global})
			continue
		}
		d, ok := defs[local]
		if !ok {
			t.Fatalf("data message for undefined local type %d", local)
		}
		m := Msg{Local: local, Global: d.global, Fields: map[uint8][]byte{}}
		for _, f := range d.fields {
			if pos+int(f.size) > end {
				t.Fatalf("truncated data message")
			}
			m.Fields[f.num] = b[pos : pos+int(f.size)]
			pos += int(f.size)
		}
		msgs = append(msgs, m)
	}
	return msgs
}

// Data returns the data messages with the given global message number.
func Data(msgs []Msg, global uint16) []Msg {
	var out []Msg
	for _, m := range msgs {
		if !m.IsDef && m.Global == global {
			out = append(out, m)
		}
	}
	return out
}

func (m Msg) raw(t testing.TB, num uint8, size int) []byte {
	t.Helper()
	f, ok := m.Fields[num]
	if !ok || len(f) != size {
		t.Fatalf("message %d has no %d-byte field %d", m.Global, size, num)
	}
	return f
}

// U8 reads an unsigned 8-bit field.
func (m Msg) U8(t testing.TB, num uint8) uint8 {
	t.Helper()
	return m.raw(t, num, 1)[0]
}

// U16 reads an unsigned 16-bit field.
func (m Msg) U16(t testing.TB, num uint8) uint16 {
	t.Helper()
	return binary.LittleEndian.Uint16(m.raw(t, num, 2))
}

// I16 reads a signed 16-bit field.
func (m Msg) I16(t testing.TB, num uint8) int16 {
	t.Helper()
	return int16(m.U16(t, num)) //nolint:gosec // Two's-complement reinterpretation of the raw field.
}

// U32 reads an unsigned 32-bit field.
func (m Msg) U32(t testing.TB, num uint8) uint32 {
	t.Helper()
	return binary.LittleEndian.Uint32(m.raw(t, num, 4))
}

// I32 reads a signed 32-bit field.
func (m Msg) I32(t testing.TB, num uint8) int32 {
	t.Helper()
	return int32(m.U32(t, num)) //nolint:gosec // Two's-complement reinterpretation of the raw field.
}
