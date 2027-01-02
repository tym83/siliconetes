// Package pgcard binds the Verilated datapath of the PostgreSQL expansion card
// (rtl/pgcard: page buffer, scan_filter with mvcc_vis, crc32c) through cgo.
// A Card is safe for concurrent use; every call holds the card lock.
package pgcard

/*
#cgo CXXFLAGS: -std=c++17
#cgo LDFLAGS: -L${SRCDIR}/../../emu/pgcard -lpgcard -lstdc++ -lm -lpthread
#include "../../emu/pgcard/pgcard.h"
#include <stdlib.h>
*/
import "C"

import (
	"errors"
	"sync"
	"unsafe"
)

// Sizes fixed by the RTL parameters of pgcard_top.
const (
	PageSize = 8192
	NXIP     = C.PGC_NXIP
	NTerm    = C.PGC_NTERM
)

// Comparison operators of a predicate term.
const (
	OpEQ = 0
	OpNE = 1
	OpLT = 2
	OpLE = 3
	OpGT = 4
	OpGE = 5
)

// Output kinds of scan_filter.
const (
	KindMatch = 0 // visible, predicate holds
	KindClog  = 1 // needs pg_xact for Xid (Res tells xmin or xmax)
	KindSlow  = 2 // visibility must be decided by the firmware
	KindPred  = 3 // visible, predicate must be evaluated by the firmware
)

// mvcc_vis result codes.
const (
	ResInvisible = 0
	ResVisible   = 1
	ResClogXmin  = 2
	ResClogXmax  = 3
	ResSlow      = 4
)

// Snapshot is what the card needs of a PostgreSQL MVCC snapshot.
type Snapshot struct {
	Xmin, Xmax uint32
	Xip        []uint32 // running xids; more than NXIP sets the overflow flag
	CurXid     uint32
	CurCid     uint32
}

// Term compares a fixed-width integer attribute at byte Off from t_hoff with Val.
type Term struct {
	Off  uint32
	Int8 bool
	Op   uint32
	Val  int64
}

// Out is one scan_filter output.
type Out struct {
	Off  uint16
	Kind uint8
	Res  uint8
	Xid  uint32
}

// ScanResult reports one page scan.
type ScanResult struct {
	Outs   []Out
	Cycles uint64 // clocks from start to done
	Tuples uint32 // LP_NORMAL tuples examined
}

// Stats are the card counters since power-on.
type Stats struct {
	Cycles, DMACycles, ScanCycles, CRCCycles               uint64
	PagesLoaded, Scans, Tuples, Outputs, CRCBytes, CRCMsgs uint64
}

// Card is one emulated PostgreSQL card datapath.
type Card struct {
	mu   sync.Mutex // serializes calls into the simulation
	slot sync.Mutex // owner of the page buffer between LoadPage and Scan
	c    *C.pgc_t
}

// Acquire takes the page buffer for a load-and-scan sequence; instances that
// share the card queue here.
func (k *Card) Acquire() { k.slot.Lock() }

// Release returns the page buffer.
func (k *Card) Release() { k.slot.Unlock() }

// New powers on a card.
func New() *Card { return &Card{c: C.pgc_new()} }

// Close frees the simulation.
func (k *Card) Close() {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.c != nil {
		C.pgc_free(k.c)
		k.c = nil
	}
}

// LoadPage DMAs an 8 KB page into the page buffer and returns the clocks spent.
func (k *Card) LoadPage(page []byte) (uint64, error) {
	if len(page) != PageSize {
		return 0, errors.New("pgcard: page must be 8192 bytes")
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	return uint64(C.pgc_load_page(k.c, (*C.uint8_t)(unsafe.Pointer(&page[0])))), nil
}

// WriteWord writes one 64-bit word of the page buffer (hint bit write-back).
func (k *Card) WriteWord(addr uint32, w uint64) {
	k.mu.Lock()
	defer k.mu.Unlock()
	C.pgc_write_word(k.c, C.uint32_t(addr), C.uint64_t(w))
}

// Scan runs scan_filter over line pointers first..last of the loaded page.
func (k *Card) Scan(s Snapshot, terms []Term, first, last uint16) (ScanResult, error) {
	if len(terms) > NTerm {
		return ScanResult{}, errors.New("pgcard: too many predicate terms")
	}
	var cs C.pgc_snap_t
	cs.xmin, cs.xmax = C.uint32_t(s.Xmin), C.uint32_t(s.Xmax)
	cs.cur_xid, cs.cur_cid = C.uint32_t(s.CurXid), C.uint32_t(s.CurCid)
	cs.xcnt = C.uint32_t(len(s.Xip))
	if len(s.Xip) > NXIP {
		cs.overflow = 1
	}
	for i := 0; i < len(s.Xip) && i < NXIP; i++ {
		cs.xip[i] = C.uint32_t(s.Xip[i])
	}
	var cp C.pgc_pred_t
	cp.n = C.uint32_t(len(terms))
	for i, t := range terms {
		cp.off[i] = C.uint32_t(t.Off)
		if t.Int8 {
			cp.w8[i] = 1
		}
		cp.op[i] = C.uint32_t(t.Op)
		cp.val[i] = C.int64_t(t.Val)
	}
	const maxOut = 512 // MaxHeapTuplesPerPage is 291 for 8 KB pages
	buf := (*[maxOut]C.pgc_out_t)(C.malloc(C.size_t(maxOut) * C.size_t(unsafe.Sizeof(C.pgc_out_t{}))))
	defer C.free(unsafe.Pointer(buf))
	var cyc C.uint64_t
	var ntup C.uint32_t
	k.mu.Lock()
	n := int(C.pgc_scan(k.c, &cs, &cp, C.uint16_t(first), C.uint16_t(last), &buf[0], maxOut, &cyc, &ntup))
	k.mu.Unlock()
	r := ScanResult{Cycles: uint64(cyc), Tuples: uint32(ntup), Outs: make([]Out, n)}
	for i := 0; i < n; i++ {
		r.Outs[i] = Out{Off: uint16(buf[i].off), Kind: uint8(buf[i].kind), Res: uint8(buf[i].res), Xid: uint32(buf[i].xid)}
	}
	return r, nil
}

// CRC32C computes the CRC-32C of data on the card and returns it with the clocks spent.
func (k *Card) CRC32C(data []byte) (uint32, uint64) {
	k.mu.Lock()
	defer k.mu.Unlock()
	var cyc C.uint64_t
	var p *C.uint8_t
	if len(data) > 0 {
		p = (*C.uint8_t)(unsafe.Pointer(&data[0]))
	} else {
		var zero [1]byte
		p = (*C.uint8_t)(unsafe.Pointer(&zero[0]))
	}
	crc := C.pgc_crc32c(k.c, p, C.uint32_t(len(data)), &cyc)
	return uint32(crc), uint64(cyc)
}

// Stats returns the card counters.
func (k *Card) Stats() Stats {
	k.mu.Lock()
	defer k.mu.Unlock()
	var s C.pgc_stats_t
	C.pgc_stats(k.c, &s)
	return Stats{
		Cycles: uint64(s.cycles), DMACycles: uint64(s.dma_cycles), ScanCycles: uint64(s.scan_cycles),
		CRCCycles: uint64(s.crc_cycles), PagesLoaded: uint64(s.pages_loaded), Scans: uint64(s.scans),
		Tuples: uint64(s.tuples), Outputs: uint64(s.outputs), CRCBytes: uint64(s.crc_bytes), CRCMsgs: uint64(s.crc_msgs),
	}
}
