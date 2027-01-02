// Package chip binds the Verilated object store engine (rtl/ose) through cgo.
// Every call is one bus transaction of the host interface; the caller serializes access.
package chip

/*
#cgo CXXFLAGS: -std=c++17
#cgo LDFLAGS: -L${SRCDIR}/../../emu/chip -lchip -lstdc++ -lm -lpthread
#include "../../emu/chip/chip.h"
#include <stdlib.h>
*/
import "C"

import (
	"errors"
	"unsafe"
)

// Opcodes of the object store engine.
const (
	OpNop     = 0
	OpGet     = 1
	OpCreate  = 2
	OpUpdate  = 3
	OpDelete  = 4
	OpScan    = 5
	OpHist    = 6
	OpSub     = 7
	OpCompact = 8
	OpReplay  = 9
)

// Status codes returned by the engine.
const (
	StOK        = 0
	StNotFound  = 1
	StExists    = 2
	StMismatch  = 3
	StFull      = 4
	StRingFull  = 5
	StBadCmd    = 6
	StCompacted = 7
)

// Slot flags.
const (
	FlagTombstone = 1
	FlagCreate    = 2
)

const NullSlot = 0xFFFFFFFF

type Config struct {
	Log2Buckets, Log2Dirs, Log2Slots, Log2Ring uint32
	LatSRAM, LatDRAM                           uint32
}

type Resp struct {
	Status, Last uint8
	Rev          uint64
	Slot, Dir    uint32
	RecRev       uint64
	RecCRev      uint64
	RecPrev      uint32
	RecLease     uint64
	RecVPtr      uint64
	RecVLen      uint32
	RecFlags     uint32
	Count        uint32
}

type Event struct {
	Rev   uint64
	Slot  uint32
	Match [4]uint64
	Cycle uint64
}

type Slot struct {
	Rev, CRev, Lease, VPtr uint64
	Prev, Dir, VLen, Flags uint32
}

type Stats struct {
	Cycles, SRAMReads, SRAMWrites, DRAMReads, DRAMWrites, DMAWords, Commands uint64
	CurRev, CompactRev                                                       uint64
	SlotsUsed, KeysUsed                                                      uint32
}

type Chip struct{ c *C.chip_t }

func New(cfg Config) *Chip {
	cc := C.chip_cfg_t{
		log2_buckets: C.uint32_t(cfg.Log2Buckets), log2_dirs: C.uint32_t(cfg.Log2Dirs),
		log2_slots: C.uint32_t(cfg.Log2Slots), log2_ring: C.uint32_t(cfg.Log2Ring),
		lat_sram: C.uint32_t(cfg.LatSRAM), lat_dram: C.uint32_t(cfg.LatDRAM),
	}
	return &Chip{c: C.chip_new(&cc)}
}

func (ch *Chip) Close() { C.chip_free(ch.c) }

// WriteKey DMAs a key or prefix into the command key buffer.
func (ch *Chip) WriteKey(k []byte) {
	if len(k) == 0 {
		C.chip_write_key(ch.c, nil, 0)
		return
	}
	C.chip_write_key(ch.c, (*C.uint8_t)(unsafe.Pointer(&k[0])), C.uint32_t(len(k)))
}

func (ch *Chip) Key(dir uint32) string {
	n := uint32(C.chip_key_len(ch.c, C.uint32_t(dir)))
	if n == 0 {
		return ""
	}
	b := make([]byte, n)
	C.chip_read_key(ch.c, C.uint32_t(dir), (*C.uint8_t)(unsafe.Pointer(&b[0])), C.uint32_t(n))
	return string(b)
}

func (ch *Chip) ReadSlot(slot uint32) Slot {
	var s C.chip_slot_t
	C.chip_read_slot(ch.c, C.uint32_t(slot), &s)
	return Slot{Rev: uint64(s.rev), CRev: uint64(s.crev), Lease: uint64(s.lease), VPtr: uint64(s.vptr),
		Prev: uint32(s.prev), Dir: uint32(s.dir), VLen: uint32(s.vlen), Flags: uint32(s.flags)}
}

// Cmd runs one command and returns its responses (streams for SCAN, HIST and COMPACT).
func (ch *Chip) Cmd(op uint8, klen int, rev, vptr uint64, vlen uint32, lease uint64, arg uint32, rev2 uint64) ([]Resp, error) {
	if C.chip_cmd(ch.c, C.uint8_t(op), C.uint16_t(klen), C.uint64_t(rev), C.uint64_t(vptr), C.uint32_t(vlen),
		C.uint64_t(lease), C.uint32_t(arg), C.uint64_t(rev2)) != 0 {
		return nil, errors.New("chip: command timed out")
	}
	var n C.uint32_t
	p := C.chip_resps(ch.c, &n)
	src := unsafe.Slice(p, int(n))
	out := make([]Resp, len(src))
	for i, r := range src {
		out[i] = Resp{Status: uint8(r.status), Last: uint8(r.last), Rev: uint64(r.rev), Slot: uint32(r.slot),
			Dir: uint32(r.dir), RecRev: uint64(r.rec_rev), RecCRev: uint64(r.rec_crev), RecPrev: uint32(r.rec_prev),
			RecLease: uint64(r.rec_lease), RecVPtr: uint64(r.rec_vptr), RecVLen: uint32(r.rec_vlen),
			RecFlags: uint32(r.rec_flags), Count: uint32(r.count)}
	}
	return out, nil
}

// Events drains the commit stream.
func (ch *Chip) Events() []Event {
	var n C.uint32_t
	p := C.chip_events(ch.c, &n)
	if n == 0 {
		return nil
	}
	src := unsafe.Slice(p, int(n))
	out := make([]Event, len(src))
	for i, e := range src {
		out[i] = Event{Rev: uint64(e.rev), Slot: uint32(e.slot), Cycle: uint64(e.cycle)}
		for j := 0; j < 4; j++ {
			out[i].Match[j] = uint64(e.match[j])
		}
	}
	C.chip_clear_events(ch.c)
	return out
}

func (ch *Chip) LastCmdCycles() uint64 { return uint64(C.chip_cmd_cycles(ch.c)) }

func (ch *Chip) Stats() Stats {
	var s C.chip_stats_t
	C.chip_stats(ch.c, &s)
	return Stats{Cycles: uint64(s.cycles), SRAMReads: uint64(s.sram_reads), SRAMWrites: uint64(s.sram_writes),
		DRAMReads: uint64(s.dram_reads), DRAMWrites: uint64(s.dram_writes), DMAWords: uint64(s.dma_words),
		Commands: uint64(s.commands), CurRev: uint64(s.cur_rev), CompactRev: uint64(s.compact_rev),
		SlotsUsed: uint32(s.slots_used), KeysUsed: uint32(s.keys_used)}
}

func (ch *Chip) TraceOpen(path string) {
	cs := C.CString(path)
	defer C.free(unsafe.Pointer(cs))
	C.chip_trace_open(ch.c, cs)
}

func (ch *Chip) TraceClose() { C.chip_trace_close(ch.c) }
