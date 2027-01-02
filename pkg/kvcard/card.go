// Package kvcard binds the Verilated datapath of the Valkey expansion card
// (rtl/kvcard: kv_probe with its slot table, key heap and key buffer, and
// crc16_slot) through cgo, and models the card firmware on top of it (Store).
//
// The interface between the two is deliberately narrow: one command
// descriptor (Cmd plus key bytes) in, a list of completions out. This is the
// shape the card keeps when it becomes a vfio-user PCIe device of the QEMU
// machine (design.ru.md, section 13): a submission queue of descriptors, key
// bytes by DMA and a completion queue. A Card is safe for concurrent use;
// every call holds the card lock.
package kvcard

/*
#cgo CXXFLAGS: -std=c++17
#cgo LDFLAGS: -L${SRCDIR}/../../emu/kvcard -lkvcard -lstdc++ -lm -lpthread
#include "../../emu/kvcard/kvcard.h"
#include <stdlib.h>
*/
import "C"

import (
	"sync"
	"unsafe"
)

// Sizes fixed by the RTL parameters of kvcard_top.
const (
	SlotBits  = C.KVC_SLOT_AW
	Slots     = 1 << SlotBits
	HeapWords = 1 << C.KVC_KEY_AW
	MaxKey    = C.KVC_MAX_KEY
)

// Probe engine commands.
const (
	OpGet    = C.KVC_GET
	OpSet    = C.KVC_SET
	OpDel    = C.KVC_DEL
	OpIncr   = C.KVC_INCR
	OpExpire = C.KVC_EXPIRE
	OpScan   = C.KVC_SCAN
	OpFlush  = C.KVC_FLUSH
)

// OpNames are the names of the commands, indexed by op.
var OpNames = [7]string{"GET", "SET", "DEL", "INCR", "EXPIRE", "SCAN", "FLUSH"}

// SET flags.
const (
	FlagNX      = 1
	FlagXX      = 2
	FlagKeepTTL = 4
)

// Completion statuses.
const (
	StMiss     = 0
	StHit      = 1
	StExpired  = 2
	StInserted = 3
	StUpdated  = 4
	StNop      = 5
	StFull     = 6
	StNotInt   = 7
	StOverflow = 8
	StEntry    = 9
	StEnd      = 10
	StTooLong  = 11
)

// StatusNames are the names of the completion statuses.
var StatusNames = [12]string{"MISS", "HIT", "EXPIRED", "INSERTED", "UPDATED", "NOP", "FULL", "NOTINT",
	"OVERFLOW", "ENTRY", "END", "TOOLONG"}

// Cmd is one command descriptor.
type Cmd struct {
	Op     uint32
	Flags  uint32
	IsInt  bool
	Val    uint64 // value handle, or a signed integer in two's complement
	Exp    uint64 // absolute expiry in ms, 0 = none
	Now    uint64 // card time in ms
	KPtr   uint32 // key heap word address for a new key
	Cursor uint32 // SCAN
	Count  uint32 // SCAN
}

// Completion is one result of the probe engine.
type Completion struct {
	Status                              uint32
	Found, Expired, NewKey, Last, IsInt bool
	Slot, KPtr, KLen, Probes            uint32
	Val, Exp                            uint64
}

// Stats are the card counters since power-on (after the power-on flush).
type Stats struct {
	Cycles                        uint64
	Cmds, CmdCycles               [7]uint64
	Probes, KeyBytes              uint64
	KeySlotCmds, KeySlotCycles    uint64
	HeapReadWords, HeapReadCycles uint64
	Live, Tombs                   uint32
}

// Card is one emulated Valkey card datapath.
type Card struct {
	mu sync.Mutex
	c  *C.kvc_t
}

// New powers on a card; seed starts the CRC-32C probe hash.
func New(seed uint32) *Card { return &Card{c: C.kvc_new(C.uint32_t(seed))} }

// Close frees the simulation.
func (k *Card) Close() {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.c != nil {
		C.kvc_free(k.c)
		k.c = nil
	}
}

func b2u(b bool) C.uint32_t {
	if b {
		return 1
	}
	return 0
}

// Exec runs one command and returns its completions and the clocks from
// presenting the command to taking its last completion.
func (k *Card) Exec(cmd Cmd, key []byte) ([]Completion, uint64) {
	var cc C.kvc_cmd_t
	cc.op, cc.flags, cc.isint = C.uint32_t(cmd.Op), C.uint32_t(cmd.Flags), b2u(cmd.IsInt)
	cc.val, cc.exp, cc.now = C.uint64_t(cmd.Val), C.uint64_t(cmd.Exp), C.uint64_t(cmd.Now)
	cc.kptr, cc.cursor, cc.count = C.uint32_t(cmd.KPtr), C.uint32_t(cmd.Cursor), C.uint32_t(cmd.Count)
	max := 1
	if cmd.Op == OpScan {
		max = int(cmd.Count) + 1
		if max > Slots+1 {
			max = Slots + 1
		}
	}
	buf := (*C.kvc_res_t)(C.malloc(C.size_t(max) * C.size_t(unsafe.Sizeof(C.kvc_res_t{}))))
	defer C.free(unsafe.Pointer(buf))
	var kp *C.uint8_t
	if len(key) > 0 {
		kp = (*C.uint8_t)(C.CBytes(key))
		defer C.free(unsafe.Pointer(kp))
	}
	var cyc C.uint64_t
	k.mu.Lock()
	n := int(C.kvc_exec(k.c, &cc, kp, C.uint32_t(len(key)), buf, C.int(max), &cyc))
	k.mu.Unlock()
	rs := unsafe.Slice(buf, max)
	out := make([]Completion, n)
	for i := 0; i < n; i++ {
		r := rs[i]
		out[i] = Completion{Status: uint32(r.status), Found: r.found != 0, Expired: r.expired != 0,
			NewKey: r.newkey != 0, Last: r.last != 0, IsInt: r.isint != 0, Slot: uint32(r.slot),
			KPtr: uint32(r.kptr), KLen: uint32(r.klen), Probes: uint32(r.probes), Val: uint64(r.val), Exp: uint64(r.exp)}
	}
	return out, uint64(cyc)
}

// KeySlot computes the Redis Cluster hash slot of key on crc16_slot and
// returns it with the CRC16 of the hashed bytes, whether a hashtag was used
// and the clocks spent.
func (k *Card) KeySlot(key []byte) (slot, crc uint16, tag bool, cycles uint64) {
	var kp *C.uint8_t
	if len(key) > 0 {
		kp = (*C.uint8_t)(C.CBytes(key))
		defer C.free(unsafe.Pointer(kp))
	}
	var cr, tg C.uint32_t
	var cyc C.uint64_t
	k.mu.Lock()
	s := C.kvc_keyslot(k.c, kp, C.uint32_t(len(key)), &cr, &tg, &cyc)
	k.mu.Unlock()
	return uint16(s), uint16(cr), tg != 0, uint64(cyc)
}

// ReadKey reads klen key bytes at key heap word address kptr.
func (k *Card) ReadKey(kptr, klen uint32) ([]byte, uint64) {
	if klen == 0 {
		return []byte{}, 0
	}
	buf := (*C.uint8_t)(C.malloc(C.size_t(klen + 8)))
	defer C.free(unsafe.Pointer(buf))
	var cyc C.uint64_t
	k.mu.Lock()
	C.kvc_read_key(k.c, C.uint32_t(kptr), C.uint32_t(klen), buf, &cyc)
	k.mu.Unlock()
	return C.GoBytes(unsafe.Pointer(buf), C.int(klen)), uint64(cyc)
}

// Stats returns the card counters.
func (k *Card) Stats() Stats {
	var s C.kvc_stats_t
	k.mu.Lock()
	C.kvc_stats(k.c, &s)
	k.mu.Unlock()
	out := Stats{Cycles: uint64(s.cycles), Probes: uint64(s.probes), KeyBytes: uint64(s.key_bytes),
		KeySlotCmds: uint64(s.keyslot_cmds), KeySlotCycles: uint64(s.keyslot_cycles),
		HeapReadWords: uint64(s.heap_read_words), HeapReadCycles: uint64(s.heap_read_cycles),
		Live: uint32(s.live), Tombs: uint32(s.tombs)}
	for i := 0; i < 7; i++ {
		out.Cmds[i] = uint64(s.cmds[i])
		out.CmdCycles[i] = uint64(s.cmd_cycles[i])
	}
	return out
}
