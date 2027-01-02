package heap

import (
	"encoding/binary"
	"fmt"
)

// Type OIDs from src/include/catalog/pg_type.dat.
const (
	BoolOID    = 16
	Int8OID    = 20
	Int2OID    = 21
	Int4OID    = 23
	TextOID    = 25
	NumericOID = 1700
	UnknownOID = 705
)

// Datum is a value of one of the supported types.
type Datum struct {
	Null bool
	I    int64  // int2, int4, int8, bool (0/1)
	S    string // text
}

// Column describes one attribute (pg_attribute: atttypid, attlen, attalign).
type Column struct {
	Name    string
	Type    uint32
	NotNull bool
}

// Len returns attlen: -1 for varlena.
func (c Column) Len() int {
	switch c.Type {
	case BoolOID:
		return 1
	case Int2OID:
		return 2
	case Int4OID:
		return 4
	case Int8OID:
		return 8
	}
	return -1
}

// AlignOf returns attalign in bytes: 'c' 1, 's' 2, 'i' 4, 'd' 8.
func (c Column) AlignOf() int {
	switch c.Type {
	case BoolOID:
		return 1
	case Int2OID:
		return 2
	case Int8OID:
		return 8
	}
	return 4 // int4 and text ('i')
}

// FixedOffsets returns attcacheoff for every column: the byte offset from
// t_hoff when no column before it is NULL, or -1 once a varlena column precedes.
func FixedOffsets(cols []Column) []int {
	out := make([]int, len(cols))
	off := 0
	for i, c := range cols {
		if off < 0 {
			out[i] = -1
			continue
		}
		if c.Len() < 0 {
			out[i] = -1
			off = -1
			continue
		}
		off = Align(off, c.AlignOf())
		out[i] = off
		off += c.Len()
	}
	return out
}

// Form builds a heap tuple (heap_form_tuple + heap_fill_tuple) with the given
// header fields. Text values shorter than 127 bytes use the 1-byte varlena header.
func Form(cols []Column, vals []Datum, xmin, xmax, cid uint32, infomask uint16) []byte {
	natts := len(cols)
	hasNull := false
	for _, v := range vals {
		if v.Null {
			hasNull = true
		}
	}
	hoff := TupleHeaderLen
	if hasNull {
		hoff += (natts + 7) / 8
		infomask |= HasNull
	}
	hoff = Align(hoff, MaxAlign)
	data := make([]byte, 0, 64)
	pad := func(a int) {
		for len(data)%a != 0 {
			data = append(data, 0)
		}
	}
	for i, c := range cols {
		v := vals[i]
		if v.Null {
			continue
		}
		switch c.Type {
		case BoolOID:
			data = append(data, byte(v.I&1))
		case Int2OID:
			pad(2)
			data = binary.LittleEndian.AppendUint16(data, uint16(v.I))
		case Int4OID:
			pad(4)
			data = binary.LittleEndian.AppendUint32(data, uint32(v.I))
		case Int8OID:
			pad(8)
			data = binary.LittleEndian.AppendUint64(data, uint64(v.I))
		default: // text
			infomask |= HasVarWidth
			b := []byte(v.S)
			if len(b)+1 <= 127 {
				data = append(data, byte((len(b)+1)<<1|1))
			} else {
				pad(4)
				data = binary.LittleEndian.AppendUint32(data, uint32(len(b)+4)<<2)
			}
			data = append(data, b...)
		}
	}
	t := make([]byte, hoff+len(data))
	le.PutUint32(t[0:], xmin)
	le.PutUint32(t[4:], xmax)
	le.PutUint32(t[8:], cid)
	le.PutUint16(t[18:], uint16(natts)&NattsMask)
	le.PutUint16(t[20:], infomask)
	t[22] = byte(hoff)
	if hasNull {
		for i, v := range vals {
			if !v.Null {
				t[TupleHeaderLen+i/8] |= 1 << (i % 8)
			}
		}
	}
	copy(t[hoff:], data)
	return t
}

// Deform extracts the attribute values of a tuple (heap_deform_tuple).
func Deform(cols []Column, t []byte) ([]Datum, error) {
	natts := int(Infomask2(t) & NattsMask)
	hasNull := Infomask(t)&HasNull != 0
	hoff := Hoff(t)
	out := make([]Datum, len(cols))
	off := 0
	d := t[hoff:]
	for i, c := range cols {
		if i >= natts || (hasNull && t[TupleHeaderLen+i/8]&(1<<(i%8)) == 0) {
			out[i] = Datum{Null: true}
			continue
		}
		switch c.Type {
		case BoolOID:
			out[i] = Datum{I: int64(d[off])}
			off++
		case Int2OID:
			off = Align(off, 2)
			out[i] = Datum{I: int64(int16(le.Uint16(d[off:])))}
			off += 2
		case Int4OID:
			off = Align(off, 4)
			out[i] = Datum{I: int64(int32(le.Uint32(d[off:])))}
			off += 4
		case Int8OID:
			off = Align(off, 8)
			out[i] = Datum{I: int64(le.Uint64(d[off:]))}
			off += 8
		default:
			if off >= len(d) {
				return nil, fmt.Errorf("heap: tuple too short")
			}
			if d[off]&1 == 1 { // 1-byte header
				n := int(d[off]>>1) - 1
				out[i] = Datum{S: string(d[off+1 : off+1+n])}
				off += 1 + n
			} else {
				off = Align(off, 4)
				n := int(le.Uint32(d[off:])>>2) - 4
				out[i] = Datum{S: string(d[off+4 : off+4+n])}
				off += 4 + n
			}
		}
	}
	return out, nil
}
