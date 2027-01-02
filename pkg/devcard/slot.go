// Package devcard is the device card firmware of one node: it drives the Verilated expansion slot
// (emu/dev: xbus + gpu_card + evt_fabric) through cgo, enumerates the card that discovery reports,
// and reads its health telemetry. The Slot type is one-to-one with the C API; it is not safe for
// concurrent use, the Firmware type serializes access.
package devcard

/*
#cgo CXXFLAGS: -std=c++17
#cgo LDFLAGS: -L${SRCDIR}/../../emu/dev -ldev -lstdc++ -lm -lpthread
#include "../../emu/dev/dev.h"
*/
import "C"

import "unsafe"

// Trace event kinds (emu/dev/dev.h).
const (
	EvPrsnt   = 1
	EvPresent = 2
	EvLTSSM   = 3
	EvLink    = 4
	EvCfgReq  = 5
	EvDesc    = 6
	EvIRQ     = 7
	EvFault   = 8
	EvInject  = 9
	EvAttach  = 10
	EvDescV   = 11
)

// LTSSM states of xbus_ltssm.
var LTSSMName = []string{"Detect", "Polling", "Configuration", "L0", "Recovery"}

// Fault-injection opcodes of gpu_card.
const (
	FiTempRamp  = 1
	FiECCStorm  = 2
	FiXid       = 3
	FiOffBus    = 4
	FiRemove    = 5
	FiInsert    = 6
	FiLinkError = 7
)

type Event struct {
	Cycle       uint64
	Kind, Value uint32
}

type Status struct {
	Cycle                                                      uint64
	LTSSM, Present, LinkUp, Attached, PrsntN, IRQ, Fault, Xid uint32
	DescValid                                                  uint32
}

type Slot struct{ p *C.devslot_t }

func NewSlot() *Slot   { return &Slot{p: C.dev_new()} }
func (s *Slot) Close() { C.dev_free(s.p) }
func (s *Slot) Reset() { C.dev_reset(s.p) }

// Step runs n cycles, or fewer if stopOnIRQ and the CPU interrupt is raised; returns cycles run.
func (s *Slot) Step(n uint64, stopOnIRQ bool) uint64 {
	f := C.int(0)
	if stopOnIRQ {
		f = 1
	}
	return uint64(C.dev_step(s.p, C.uint64_t(n), f))
}

func (s *Slot) Status() Status {
	var st C.dev_status_t
	C.dev_status(s.p, &st)
	return Status{uint64(st.cycle), uint32(st.ltssm), uint32(st.present), uint32(st.link_up),
		uint32(st.attached), uint32(st.prsnt_n), uint32(st.irq_cpu), uint32(st.fault_irq),
		uint32(st.xid), uint32(st.desc_valid)}
}

func (s *Slot) Inject(op, arg uint32) { C.dev_inject(s.p, C.uint32_t(op), C.uint32_t(arg)) }

func b2i(b bool) C.int {
	if b {
		return 1
	}
	return 0
}

// Cfg performs a configuration request; err is the bus error flag (all-ones data on error).
func (s *Slot) Cfg(slot uint32, wr bool, addr, wdata uint32) (uint32, bool) {
	var r C.uint32_t
	e := C.dev_cfg(s.p, C.uint32_t(slot), b2i(wr), C.uint32_t(addr), C.uint32_t(wdata), &r)
	return uint32(r), e != 0
}

func (s *Slot) Window(slot, bar uint32, en bool, base, limit uint32) {
	C.dev_window(s.p, C.uint32_t(slot), C.uint32_t(bar), b2i(en), C.uint32_t(base), C.uint32_t(limit))
}

func (s *Slot) MM(wr bool, addr, wdata uint32) (uint32, bool) {
	var r C.uint32_t
	e := C.dev_mm(s.p, b2i(wr), C.uint32_t(addr), C.uint32_t(wdata), &r)
	return uint32(r), e != 0
}

func (s *Slot) Evt(wr bool, addr, wdata uint32) uint32 {
	return uint32(C.dev_evt(s.p, b2i(wr), C.uint32_t(addr), C.uint32_t(wdata)))
}

// Desc takes one descriptor record if one is pending.
func (s *Slot) Desc() []uint32 {
	var b [16]C.uint32_t
	n := int(C.dev_desc(s.p, &b[0], 16))
	out := make([]uint32, 0, n)
	for i := 0; i < n && i < 16; i++ {
		out = append(out, uint32(b[i]))
	}
	return out
}

// Events drains the harness trace buffer.
func (s *Slot) Events() []Event {
	var out []Event
	buf := make([]C.dev_event_t, 4096)
	for {
		n := int(C.dev_events(s.p, (*C.dev_event_t)(unsafe.Pointer(&buf[0])), C.int(len(buf))))
		for i := 0; i < n; i++ {
			out = append(out, Event{uint64(buf[i].cycle), uint32(buf[i].kind), uint32(buf[i].value)})
		}
		if n < len(buf) {
			return out
		}
	}
}
