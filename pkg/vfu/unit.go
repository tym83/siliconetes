package vfu

import (
	"sync"
)

// PCI IDs of the kube-silicon units and cards (docs/qemu-machine.md).
const (
	VendorKS = 0x4b53 // "KS"; emulation only, not registered with PCI-SIG

	DevBoot      = 0x0001
	DevOSE       = 0x0002
	DevEvt       = 0x0003
	DevAPI       = 0x0004
	DevAdmission = 0x0005
	DevReconcile = 0x0006
	DevScheduler = 0x0007
	DevSHA       = 0x0008

	DevNetCard    = 0x0101 // expansion cards
	DevGitOpsCard = 0x0102
	DevPGCard     = 0x0103

	ClassUnit = 0x088000 // base system peripheral, other
)

// Common unit register block at the start of BAR0 (docs/qemu-machine.md).
const (
	RegMagic   = 0x000
	RegUnit    = 0x004
	RegCaps    = 0x008
	RegCtrl    = 0x00c
	RegStatus  = 0x010
	RegErr     = 0x014
	RegCycLo   = 0x018
	RegCycHi   = 0x01c
	RegCmd     = 0x020
	RegArg0    = 0x024
	RegRes0    = 0x034
	RegLog     = 0x040
	RegTCycLo  = 0x044
	RegTCycHi  = 0x048
	RegCfg0    = 0x100
	RegUnitOwn = 0x200 // unit-specific registers start here

	UnitMagic = 0x3155534b // "KSU1"

	CapRTL    = 1 << 0 // cycle registers hold cycles of Verilated RTL
	CapWindow = 1 << 1 // BAR1 is a window (for example the NVM image)

	CtrlEnable = 1 << 0

	StEnabled = 1 << 0
	StBusy    = 1 << 1
	StDone    = 1 << 2
	StError   = 1 << 3

	LogValid = 0x100
	unitBAR0 = 4096
)

// Result is what a unit command reports back through the common registers.
type Result struct {
	Err    uint32    // 0: done, otherwise the unit error code (STATUS.ERROR is set)
	Cycles uint64    // RTL cycles of the command (0 for functional models)
	Res    [3]uint32 // RES0..RES2
}

// UnitOps are the unit-specific behaviours. Every field is optional.
type UnitOps struct {
	// Command runs a CMD write asynchronously; STATUS.BUSY is set meanwhile, and the unit signals
	// its MSI vector when the command finishes.
	Command func(cmd uint32, args [4]uint32, cfg [32]uint32) Result
	// Enable is called when the firmware sets CTRL.ENABLE; an error keeps the unit disabled.
	Enable func(cfg [32]uint32) error
	// Disable is called when the firmware clears CTRL.ENABLE of an enabled unit (intake stops).
	Disable func()
	// ReadReg and WriteReg serve unit-specific registers at RegUnitOwn and above.
	ReadReg  func(off uint32) uint32
	WriteReg func(off uint32, v uint32)
	// BAR1 is an optional second region (for example a read-only window).
	BAR1      BAR
	ReadBAR1  func(off uint64, p []byte)
	WriteBAR1 func(off uint64, p []byte)
	// TotalCycles reports the unit's RTL cycle counter since power-on.
	TotalCycles func() uint64
	Attach      func()
	Detach      func()
}

// Unit is a kube-silicon unit: a root-complex integrated endpoint whose BAR0 starts with the
// common register block. It implements Device, Attacher and Resetter.
type Unit struct {
	ID      uint16
	Version uint16
	Caps    uint32
	Ops     UnitOps
	Log     Logger

	mu     sync.Mutex
	ctrl   uint32
	status uint32
	err    uint32
	cyc    uint64
	args   [4]uint32
	res    [3]uint32
	cfg    [32]uint32
	logbuf []byte
	notify func() error
	msis   uint64
}

// SetNotify implements Notifier.
func (u *Unit) SetNotify(f func() error) {
	u.mu.Lock()
	u.notify = f
	u.mu.Unlock()
}

// Interrupt signals the unit's MSI vector: a command finished or the unit has an event for the
// firmware. It reports whether the guest had MSI enabled.
func (u *Unit) Interrupt() bool {
	u.mu.Lock()
	f := u.notify
	u.mu.Unlock()
	if f == nil || f() != nil {
		return false
	}
	u.mu.Lock()
	u.msis++
	u.mu.Unlock()
	return true
}

// MSIs reports how many MSI messages the unit has sent since the server started.
func (u *Unit) MSIs() uint64 {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.msis
}

// Info implements Device.
func (u *Unit) Info() Info {
	in := Info{Vendor: VendorKS, Device: u.ID, SubVendor: VendorKS, SubDevice: u.ID, Class: ClassUnit,
		Revision: uint8(u.Version)}
	in.BARs[0] = BAR{Size: unitBAR0}
	in.BARs[1] = u.Ops.BAR1
	return in
}

// Console appends bytes to the unit's log stream (RegLog), which the firmware forwards to the UART.
func (u *Unit) Console(b []byte) {
	u.mu.Lock()
	u.logbuf = append(u.logbuf, b...)
	u.mu.Unlock()
}

// Cfg returns the configuration registers written by the firmware.
func (u *Unit) Cfg() [32]uint32 {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.cfg
}

// Enabled reports CTRL.ENABLE as accepted by the unit.
func (u *Unit) Enabled() bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.status&StEnabled != 0
}

// Attach implements Attacher.
func (u *Unit) Attach() {
	if u.Ops.Attach != nil {
		u.Ops.Attach()
	}
}

// Detach implements Attacher.
func (u *Unit) Detach() {
	if u.Ops.Detach != nil {
		u.Ops.Detach()
	}
}

// Reset implements Resetter: the registers return to their reset values; the model keeps its state.
func (u *Unit) Reset() {}

func (u *Unit) readReg(off uint32) uint32 {
	switch off {
	case RegMagic:
		return UnitMagic
	case RegUnit:
		return uint32(u.ID)<<16 | uint32(u.Version)
	case RegCaps:
		return u.Caps
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	switch {
	case off == RegCtrl:
		return u.ctrl
	case off == RegStatus:
		return u.status
	case off == RegErr:
		return u.err
	case off == RegCycLo:
		return uint32(u.cyc)
	case off == RegCycHi:
		return uint32(u.cyc >> 32)
	case off >= RegArg0 && off < RegArg0+16:
		return u.args[(off-RegArg0)/4]
	case off >= RegRes0 && off < RegRes0+12:
		return u.res[(off-RegRes0)/4]
	case off == RegLog:
		if len(u.logbuf) == 0 {
			return 0
		}
		c := u.logbuf[0]
		u.logbuf = u.logbuf[1:]
		return LogValid | uint32(c)
	case off == RegTCycLo || off == RegTCycHi:
		var t uint64
		if u.Ops.TotalCycles != nil {
			u.mu.Unlock()
			t = u.Ops.TotalCycles()
			u.mu.Lock()
		}
		if off == RegTCycHi {
			return uint32(t >> 32)
		}
		return uint32(t)
	case off >= RegCfg0 && off < RegCfg0+128:
		return u.cfg[(off-RegCfg0)/4]
	case off >= RegUnitOwn && u.Ops.ReadReg != nil:
		u.mu.Unlock()
		v := u.Ops.ReadReg(off)
		u.mu.Lock()
		return v
	}
	return 0
}

func (u *Unit) writeReg(off, v uint32) {
	u.mu.Lock()
	switch {
	case off == RegCtrl:
		u.ctrl = v
		if v&CtrlEnable == 0 && u.status&StEnabled != 0 {
			u.status &^= StEnabled
			u.mu.Unlock()
			if u.Ops.Disable != nil {
				u.Ops.Disable()
			}
			return
		}
		if v&CtrlEnable != 0 && u.status&StEnabled == 0 {
			cfg := u.cfg
			u.mu.Unlock()
			var err error
			if u.Ops.Enable != nil {
				err = u.Ops.Enable(cfg)
			}
			u.mu.Lock()
			if err != nil {
				u.status |= StError
				u.err = 0xee
				if u.Log != nil {
					u.Log("unit %04x: enable failed: %v", u.ID, err)
				}
			} else {
				u.status |= StEnabled
			}
		}
	case off == RegCmd:
		if u.status&StBusy != 0 {
			break
		}
		u.status = u.status&StEnabled | StBusy
		args, cfg := u.args, u.cfg
		u.mu.Unlock()
		go u.run(v, args, cfg)
		return
	case off >= RegArg0 && off < RegArg0+16:
		u.args[(off-RegArg0)/4] = v
	case off >= RegCfg0 && off < RegCfg0+128:
		u.cfg[(off-RegCfg0)/4] = v
	case off >= RegUnitOwn && u.Ops.WriteReg != nil:
		u.mu.Unlock()
		u.Ops.WriteReg(off, v)
		return
	}
	u.mu.Unlock()
}

func (u *Unit) run(cmd uint32, args [4]uint32, cfg [32]uint32) {
	var r Result
	if u.Ops.Command != nil {
		r = u.Ops.Command(cmd, args, cfg)
	} else {
		r.Err = 0xff
	}
	u.mu.Lock()
	u.cyc, u.res, u.err = r.Cycles, r.Res, r.Err
	u.status = u.status&StEnabled | StDone
	if r.Err != 0 {
		u.status |= StError
	}
	u.mu.Unlock()
	u.Interrupt() // completion: the firmware sleeps in wfi until this MSI
}

// Read implements Device.
func (u *Unit) Read(bar int, off uint64, p []byte) {
	if bar == 1 {
		if u.Ops.ReadBAR1 != nil {
			u.Ops.ReadBAR1(off, p)
		}
		return
	}
	// registers are 32 bits wide; narrower accesses see the containing word
	for i := 0; i < len(p); {
		word := uint32(off+uint64(i)) &^ 3
		v := u.readReg(word)
		for b := (uint32(off) + uint32(i)) & 3; b < 4 && i < len(p); b++ {
			p[i] = byte(v >> (8 * b))
			i++
		}
	}
}

// Write implements Device.
func (u *Unit) Write(bar int, off uint64, p []byte) {
	if bar == 1 {
		if u.Ops.WriteBAR1 != nil {
			u.Ops.WriteBAR1(off, p)
		}
		return
	}
	if len(p) == 4 && off&3 == 0 {
		u.writeReg(uint32(off), le.Uint32(p))
		return
	}
	if len(p) == 8 && off&7 == 0 {
		u.writeReg(uint32(off), le.Uint32(p))
		u.writeReg(uint32(off)+4, le.Uint32(p[4:]))
		return
	}
	// narrow writes merge into the register (read-modify-write of the stored value)
	word := uint32(off) &^ 3
	cur := u.readRegNoSide(word)
	for i := range p {
		sh := 8 * ((uint32(off) + uint32(i)) & 3)
		cur = cur&^(0xff<<sh) | uint32(p[i])<<sh
	}
	u.writeReg(word, cur)
}

func (u *Unit) readRegNoSide(off uint32) uint32 {
	if off == RegLog || off == RegCmd {
		return 0
	}
	return u.readReg(off)
}
