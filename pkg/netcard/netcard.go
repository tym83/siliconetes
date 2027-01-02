// Package netcard binds the Verilated cluster network card (rtl/netcard) through cgo and holds
// the card firmware that does not depend on the Kubernetes client: the table compiler (Service,
// EndpointSlice, NetworkPolicy and pod labels to card tables), Maglev, the table programmer and
// a reference evaluator of NetworkPolicy semantics used to check the card.
package netcard

/*
#cgo CXXFLAGS: -std=c++17
#cgo LDFLAGS: -L${SRCDIR}/../../emu/netcard -lnetcard -lstdc++ -lm -lpthread
#include "../../emu/netcard/netcard.h"
*/
import "C"

import (
	"sync"
	"unsafe"
)

// Tables of the programming port (prog_tbl).
const (
	TblSvc      = 0
	TblEP       = 1
	TblMaglev   = 2
	TblIdent    = 3
	TblRule     = 4
	TblAffFlush = 5
)

// Verdicts.
const (
	VerdictForward   = 0
	VerdictPolicy    = 1
	VerdictNoBackend = 2
)

// Reserved security identities (the numbers Cilium uses).
const (
	IDAny        = 0 // peer wildcard in a rule
	IDHost       = 1
	IDWorld      = 2
	IDRemoteNode = 6
	IDFirst      = 256 // first identity derived from labels
)

// Params are the table sizes the library was Verilated with.
type Params struct {
	S, E, M, A, I, R, FL, PAW, CAW int
}

// Header is a parsed IPv4 header as the card's parser presents it.
type Header struct {
	Src, Dst     uint32
	Sport, Dport uint16
	Proto        uint8
}

// Result is the card's decision for one header.
type Result struct {
	Verdict           uint8
	SvcHit, AffHit    bool
	Svc, EP           int
	Dst               uint32 // after DNAT
	Dport             uint16
	SrcID, DstID      uint16
	InCycle, OutCycle uint64
}

// Latency is the number of clocks from hdr_valid to out_valid.
func (r Result) Latency() uint64 { return r.OutCycle - r.InCycle }

// Flow is one flow-log record read from the card.
type Flow struct {
	Src, Dst     uint32
	Sport, Dport uint16
	Proto        uint8
	Verdict      uint8
	BackendIP    uint32
	BackendPort  uint16
	Cycle        uint64
}

// Card is one emulated network card. Methods are safe for concurrent use.
type Card struct {
	mu sync.Mutex
	c  *C.nc_t
	p  Params
}

// ReadParams returns the table sizes of the linked model.
func ReadParams() Params {
	var p C.nc_params_t
	C.nc_params(&p)
	return Params{int(p.S), int(p.E), int(p.M), int(p.A), int(p.I), int(p.R), int(p.FL), int(p.PAW), int(p.CAW)}
}

// New powers on a card (reset held for four clocks).
func New() *Card { return &Card{c: C.nc_new(), p: ReadParams()} }

func (c *Card) Close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.c != nil {
		C.nc_free(c.c)
		c.c = nil
	}
}

func (c *Card) Params() Params { return c.p }

// Prog performs one table write (one clock).
func (c *Card) Prog(tbl, addr int, data [3]uint32) {
	c.mu.Lock()
	defer c.mu.Unlock()
	d := [3]C.uint32_t{C.uint32_t(data[0]), C.uint32_t(data[1]), C.uint32_t(data[2])}
	C.nc_prog(c.c, C.uint32_t(tbl), C.uint32_t(addr), &d[0])
}

// Run sends the headers back to back and returns one result per header.
func (c *Card) Run(hs []Header, now uint16) []Result {
	if len(hs) == 0 {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	in := make([]C.nc_hdr_t, len(hs))
	for i, h := range hs {
		in[i] = C.nc_hdr_t{src: C.uint32_t(h.Src), dst: C.uint32_t(h.Dst), sport: C.uint16_t(h.Sport),
			dport: C.uint16_t(h.Dport), proto: C.uint8_t(h.Proto)}
	}
	out := make([]C.nc_res_t, len(hs))
	n := int(C.nc_run(c.c, &in[0], C.int(len(hs)), C.uint16_t(now), &out[0]))
	res := make([]Result, n)
	for i := 0; i < n; i++ {
		o := out[i]
		res[i] = Result{Verdict: uint8(o.verdict), SvcHit: o.svc_hit != 0, AffHit: o.aff_hit != 0,
			Svc: int(o.svc), EP: int(o.ep), Dst: uint32(o.dst), Dport: uint16(o.dport),
			SrcID: uint16(o.src_id), DstID: uint16(o.dst_id), InCycle: uint64(o.in_cycle), OutCycle: uint64(o.out_cycle)}
	}
	return res
}

// Counter addresses.
func (c *Card) addr(class, idx int) int { return class<<(c.p.CAW-2) | idx }
func (c *Card) CtrRule(r int) uint32    { return c.Counter(c.addr(0, r)) }
func (c *Card) CtrSvc(s int) uint32     { return c.Counter(c.addr(1, s)) }

// Global counters: forwarded, dropped by policy, dropped without backend, flow records lost.
func (c *Card) CtrGlobal() [4]uint32 {
	var g [4]uint32
	for k := range g {
		g[k] = c.Counter(c.addr(2, k))
	}
	return g
}

// Counter reads one counter through the counter port.
func (c *Card) Counter(addr int) uint32 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return uint32(C.nc_counter(c.c, C.uint32_t(addr)))
}

// Flows returns the flow-log records the card produced since the last call.
func (c *Card) Flows() []Flow {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []Flow
	buf := make([]C.nc_flow_t, 256)
	for {
		n := int(C.nc_flows(c.c, &buf[0], C.int(len(buf))))
		for i := 0; i < n; i++ {
			f := buf[i]
			out = append(out, Flow{Src: uint32(f.src), Dst: uint32(f.dst), Sport: uint16(f.sport), Dport: uint16(f.dport),
				Proto: uint8(f.proto), Verdict: uint8(f.verdict), BackendIP: uint32(f.bip), BackendPort: uint16(f.bport),
				Cycle: uint64(f.cycle)})
		}
		if n < len(buf) {
			return out
		}
	}
}

// Cycles is the number of clocks since power-on.
func (c *Card) Cycles() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return uint64(C.nc_cycles(c.c))
}

var _ = unsafe.Pointer(nil)
