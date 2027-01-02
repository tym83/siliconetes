package devcard

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// Event fabric registers and sources (rtl/evt, emu/dev/devslot_top.sv).
const (
	evtClaim    = 0x22
	srcDesc     = 4
	srcGPUFault = 5
)

// Change is what the firmware reports to the Kubernetes side.
type Change struct {
	Kind    string // added, removed, enum-failed, health
	Wall    time.Time
	Cycle   uint64
	Card    *Card
	Health  Health
	Phases  []Phase // added: hot-plug phases measured in cycles
	Message string
}

// Phase is one step of the hot-plug sequence at an exact cycle.
type Phase struct {
	Name  string
	Cycle uint64 // absolute cycle
	Delta uint64 // cycles since the injected event
}

// Firmware owns the Verilated slot and runs its clock. All methods are safe for concurrent use.
type Firmware struct {
	Node          string
	CyclesPerTick uint64        // emulated cycles per tick
	Tick          time.Duration // wall time per tick
	HealthEvery   time.Duration
	Changes       chan Change

	mu        sync.Mutex
	s         *Slot
	card      *Card
	health    Health
	masked    uint32 // fault bits masked in the card's IRQ_MASK while their condition holds
	trace     []Event
	injectAt  uint64
	injectOp  uint32
	lastPoll  time.Time
	TraceHook func(Event) // optional: every harness event, in order
}

// NewFirmware resets the slot model and configures the event fabric.
func NewFirmware(node string) *Firmware {
	f := &Firmware{Node: node, CyclesPerTick: 100, Tick: time.Millisecond,
		HealthEvery: 200 * time.Millisecond, Changes: make(chan Change, 64), s: NewSlot()}
	f.s.Reset()
	// SRC_CFG: [0] enable, [1] level (0), [4:2] priority, target CPU
	f.s.Evt(true, srcDesc, 1|3<<2)
	f.s.Evt(true, srcGPUFault, 1|4<<2)
	f.drain()
	return f
}

func (f *Firmware) Close() { f.mu.Lock(); f.s.Close(); f.mu.Unlock() }

// Run clocks the slot until ctx is done.
func (f *Firmware) Run(ctx context.Context) {
	t := time.NewTicker(f.Tick)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		f.mu.Lock()
		f.stepLocked(f.CyclesPerTick)
		if time.Since(f.lastPoll) >= f.HealthEvery {
			f.pollLocked()
		}
		f.mu.Unlock()
	}
}

// stepLocked runs n cycles, servicing interrupts as they come.
func (f *Firmware) stepLocked(n uint64) {
	for n > 0 {
		ran := f.s.Step(n, true)
		n -= ran
		if f.s.Status().IRQ != 0 {
			f.serviceLocked()
		} else if ran == 0 {
			return
		}
	}
	f.drain()
}

func (f *Firmware) drain() {
	for _, e := range f.s.Events() {
		f.trace = append(f.trace, e)
		if f.TraceHook != nil {
			f.TraceHook(e)
		}
	}
	if len(f.trace) > 100000 {
		f.trace = f.trace[len(f.trace)-50000:]
	}
}

func (f *Firmware) emit(c Change) {
	c.Wall = time.Now()
	select {
	case f.Changes <- c:
	default:
	}
}

// serviceLocked claims CPU interrupts from the event fabric until none is pending.
func (f *Firmware) serviceLocked() {
	for n := 0; ; n++ {
		id := f.s.Evt(false, evtClaim, 0)
		if id == 0 {
			return
		}
		if n > 50 {
			st := f.s.Status()
			panic(fmt.Sprintf("interrupt storm: id %d status %+v pending %x raw %x", id, st, f.s.Evt(false, 0x20, 0), f.s.Evt(false, 0x24, 0)))
		}
		switch id - 1 {
		case srcDesc:
			for {
				beats := f.s.Desc()
				if len(beats) == 0 {
					break
				}
				f.onDescriptor(beats)
			}
		case srcGPUFault:
			f.onFault()
		}
		f.s.Evt(true, evtClaim, id)
	}
}

func (f *Firmware) onDescriptor(beats []uint32) {
	f.drain()
	d, err := DecodeDescriptor(beats)
	cyc := f.s.Status().Cycle
	if err != nil {
		f.emit(Change{Kind: "enum-failed", Cycle: cyc, Message: err.Error()})
		return
	}
	switch d.Type {
	case DescAdded:
		phases := f.phasesLocked()
		start := f.s.Status().Cycle
		card := f.enumerate(d)
		card.EnumCycles = f.s.Status().Cycle - start
		card.AttachCycle = f.s.Status().Cycle
		f.drain()
		phases = append(phases, f.phase("firmware enumeration done (BARs, windows, MSI-X, BAR0 reads)", card.AttachCycle))
		f.card, f.masked = card, 0
		f.s.Evt(true, srcGPUFault, 1|4<<2)
		f.health = f.readHealth()
		f.emit(Change{Kind: "added", Cycle: card.AttachCycle, Card: card, Health: f.health, Phases: phases})
	case DescRemoved:
		phases := f.phasesLocked()
		old := f.card
		f.card = nil
		f.emit(Change{Kind: "removed", Cycle: cyc, Card: old, Phases: phases,
			Message: fmt.Sprintf("slot %d REMOVED", d.Slot)})
	default:
		f.emit(Change{Kind: "enum-failed", Cycle: cyc, Message: fmt.Sprintf("slot %d ENUM_FAILED", d.Slot)})
	}
}

func (f *Firmware) phase(name string, c uint64) Phase {
	return Phase{Name: name, Cycle: c, Delta: c - f.injectAt}
}

// phasesLocked extracts the hot-plug phases from the trace since the last injected event.
func (f *Firmware) phasesLocked() []Phase {
	var ps []Phase
	seen := map[string]bool{}
	add := func(name string, c uint64) {
		if !seen[name] {
			seen[name] = true
			ps = append(ps, f.phase(name, c))
		}
	}
	ps = append(ps, f.phase(fmt.Sprintf("fault-injection op %d (0 cycles)", f.injectOp), f.injectAt))
	var ncfg, firstCfg, lastCfg uint64
	for _, e := range f.trace {
		if e.Cycle < f.injectAt {
			continue
		}
		switch e.Kind {
		case EvPrsnt:
			add(map[uint32]string{0: "PRSNT# asserted", 1: "PRSNT# released"}[e.Value], e.Cycle)
		case EvPresent:
			add(map[uint32]string{1: "presence debounced", 0: "presence lost (debounced)"}[e.Value], e.Cycle)
		case EvLTSSM:
			add("LTSSM "+LTSSMName[e.Value%5], e.Cycle)
		case EvLink:
			add(map[uint32]string{1: "link up", 0: "link down"}[e.Value], e.Cycle)
		case EvCfgReq:
			if ncfg == 0 {
				firstCfg = e.Cycle
			}
			ncfg++
			lastCfg = e.Cycle
		case EvDescV:
			if e.Value == 1 {
				add("descriptor offered (desc_valid)", e.Cycle)
			}
		case EvIRQ:
			if e.Value == 1 {
				add("CPU interrupt (evt_fabric irq_cpu)", e.Cycle)
			}
		case EvDesc:
			add("descriptor first beat taken", e.Cycle)
		}
	}
	if ncfg > 0 {
		ps = append(ps, f.phase(fmt.Sprintf("first configuration request (of %d in discovery)", ncfg), firstCfg),
			f.phase("last discovery configuration request", lastCfg))
	}
	sortPhases(ps)
	return ps
}

func sortPhases(ps []Phase) {
	for i := 1; i < len(ps); i++ {
		for j := i; j > 0 && ps[j].Cycle < ps[j-1].Cycle; j-- {
			ps[j], ps[j-1] = ps[j-1], ps[j]
		}
	}
}

// enumerate assigns BARs, programs the xbus windows, enables memory decoding and MSI-X and reads
// the card's identity registers.
func (f *Firmware) enumerate(d Descriptor) *Card {
	s, slot := f.s, d.Slot
	c := &Card{Desc: d, Slot: slot, Product: products[d.Vendor<<16|d.Device]}
	if c.Product == "" {
		c.Product = fmt.Sprintf("device %04x:%04x", d.Vendor, d.Device)
	}
	c.UUID = cardUUID(f.Node, slot, d.Vendor, d.Device)
	c.BARBase = [2]uint32{(0xE0 + slot) << 24, (0x8 + slot) << 28}
	s.Cfg(slot, true, 0x10, c.BARBase[0])
	s.Cfg(slot, true, 0x14, c.BARBase[1])
	for bar := uint32(0); bar < 2; bar++ {
		mb := d.BARSize[bar] >> 20
		if mb == 0 {
			continue
		}
		base := c.BARBase[bar] >> 20
		s.Window(slot, bar, true, base, base+mb-1)
	}
	s.Cfg(slot, true, 0x04, 0x6)          // memory space + bus master
	s.Cfg(slot, true, 0x60, 1<<31)        // MSI-X enable
	ls, _ := s.Cfg(slot, false, 0x50, 0) // PCIe link status
	c.LinkSpeed, c.LinkWidth = (ls>>16)&0xF, (ls>>20)&0x3F
	r := func(off uint32) uint32 { v, _ := s.MM(false, c.BARBase[0]+off, 0); return v }
	c.ArchID, c.MemoryMiB, c.MIGSlices = r(RegArchID), r(RegMemSizeMB), r(RegMIGSlices)
	c.MIGProfile = r(RegMIGProf) & 7
	s.MM(true, c.BARBase[0]+RegIRQMask, faultBits)
	return c
}

func (f *Firmware) readHealth() Health {
	if f.card == nil {
		return Health{}
	}
	b := f.card.BARBase[0]
	bad := false
	r := func(off uint32) uint32 {
		v, e := f.s.MM(false, b+off, 0)
		bad = bad || e
		return v
	}
	// STATUS first: the other registers are read after it, so they never look older than the status bits
	h := Health{Cycle: f.s.Status().Cycle}
	h.Status = r(RegStatus)
	h.TempC, h.SBE, h.DBE, h.Xid = r(RegTemp), r(RegECCSBE), r(RegECCDBE), r(RegXid)
	if bad {
		// the card does not answer memory requests: it fell off the bus (Xid 79 on real GPUs)
		h = Health{Cycle: h.Cycle, Xid: 79, Status: StXid, Lost: true}
	}
	return h
}

// onFault handles the GPU fault interrupt: read telemetry, mask the active fault bits so the level
// interrupt does not storm, report the health change.
func (f *Firmware) onFault() {
	if f.card == nil {
		return
	}
	f.health = f.readHealth()
	if f.health.Lost {
		// the card cannot be masked any more: mask its fault line at the event fabric until the
		// next ADDED descriptor
		f.s.Evt(true, srcGPUFault, 0)
	} else {
		f.masked |= f.health.Status & faultBits
		f.s.MM(true, f.card.BARBase[0]+RegIRQMask, faultBits&^f.masked)
	}
	f.emit(Change{Kind: "health", Cycle: f.health.Cycle, Card: f.card, Health: f.health,
		Message: "fault interrupt"})
}

// pollLocked samples telemetry; cleared conditions are unmasked and reported.
func (f *Firmware) pollLocked() {
	f.lastPoll = time.Now()
	if f.card == nil || f.s.Status().LinkUp == 0 || f.health.Lost {
		return
	}
	h := f.readHealth()
	changed := h.Status&faultBits != f.health.Status&faultBits
	f.health = h
	if cleared := f.masked &^ h.Status; cleared != 0 {
		f.masked &^= cleared
		f.s.MM(true, f.card.BARBase[0]+RegIRQMask, faultBits&^f.masked)
	}
	if changed {
		f.emit(Change{Kind: "health", Cycle: h.Cycle, Card: f.card, Health: h, Message: "telemetry poll"})
	}
}

// Inject pulses the card's fault-injection port (plug, unplug, faults).
func (f *Firmware) Inject(op, arg uint32) uint64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.drain()
	f.injectAt, f.injectOp = f.s.Status().Cycle, op
	f.s.Inject(op, arg)
	return f.injectAt
}

// Repair clears the card's fault state, as an operator would after servicing it: Xid and ECC
// counters cleared, temperature ramped back to idle.
func (f *Firmware) Repair() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.card == nil {
		return
	}
	b := f.card.BARBase[0]
	f.s.MM(true, b+RegXid, 0)
	f.s.MM(true, b+RegECCDBE, 0)
	f.s.MM(true, b+RegECCSBE, 0)
	f.s.Inject(FiTempRamp, 35)
}

// SetMIG repartitions the card and waits until the card reports the new instance count.
func (f *Firmware) SetMIG(profile uint32) (instances uint32, cycles uint64, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.card == nil {
		return 0, 0, fmt.Errorf("no card")
	}
	b := f.card.BARBase[0]
	start := f.s.Status().Cycle
	if _, e := f.s.MM(true, b+RegMIGProf, profile); e {
		return 0, 0, fmt.Errorf("bus error")
	}
	for i := 0; i < 1000; i++ {
		v, e := f.s.MM(false, b+RegMIGProf, 0)
		if e {
			return 0, 0, fmt.Errorf("bus error")
		}
		if v>>31 == 0 {
			st, _ := f.s.MM(false, b+RegStatus, 0)
			if st&StMIGErr != 0 {
				return 0, 0, fmt.Errorf("card rejected MIG profile %d", profile)
			}
			f.card.MIGProfile = v & 7
			return (v >> 4) & 7, f.s.Status().Cycle - start, nil
		}
	}
	return 0, 0, fmt.Errorf("MIG repartition timed out")
}

// Snapshot returns the current card (nil if none), telemetry and slot status.
func (f *Firmware) Snapshot() (*Card, Health, Status) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var c *Card
	if f.card != nil {
		cc := *f.card
		c = &cc
	}
	return c, f.health, f.s.Status()
}

// Advance runs n cycles synchronously (tests and the self-test command; Run does this per tick).
func (f *Firmware) Advance(n uint64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stepLocked(n)
}

// Poll samples telemetry now (Run does this every HealthEvery).
func (f *Firmware) Poll() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pollLocked()
	f.stepLocked(0)
}
