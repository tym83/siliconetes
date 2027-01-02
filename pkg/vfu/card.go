package vfu

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Card states reported in the card contract window (C_STATE).
const (
	CardEmpty    = 0
	CardStarting = 1
	CardReady    = 2
	CardFailed   = 3
	CardStopped  = 4

	cardWin      = 0x1000
	cardMagic    = 0x3143534b // "KSC1"
	cardBAR0     = 64 << 10
	maxPhases    = 16
	cardInfoSize = 64
)

// Phase is one step of a card's insertion with its RTL cycle count.
type Phase struct {
	Name         string
	Cycle, Delta uint64 // absolute RTL cycle and cycles since the insertion
}

// Card is an expansion card whose function is an existing card firmware process. Inserting the
// card (device_add) only connects it; the card starts when the machine's firmware has powered the
// slot and enumerated it, which the server sees as Memory Space Enable in the command register.
// Then the card runs its RTL self-test, whose phases and cycle counts fill the contract window at
// BAR0+0x1000, and starts the firmware process with its host port. Removing the card
// (device_del) stops the process. State changes are signalled with the card's MSI. A machine
// whose firmware never powers the slot (for example a halted one) never starts the card.
type Card struct {
	Vendor, Device uint16
	Class          uint32
	Kind           uint32 // card-contract function class (C_CLASS)
	LinkSpeed      uint8
	LinkWidth      uint8

	// SelfTest runs on the card's RTL at insertion and returns the insertion phases.
	SelfTest func() ([]Phase, error)
	// Cmd is the card firmware started on insertion; Ready tells when it serves:
	// "tcp:HOST:PORT" or "unix:PATH" (a connection succeeds) or "delay:DURATION".
	Cmd   []string
	Env   []string
	Ready string
	// Stop runs after the firmware has been stopped on removal (for example to take the card
	// out of the packet path).
	Stop []string
	// Text is what the firmware logs about the card: what it serves.
	Text string
	Log  Logger

	mu      sync.Mutex
	state   uint32
	events  uint32
	phases  []Phase
	proc    *exec.Cmd
	exited  chan struct{}
	notify  func() error
	gen     int
	started bool
}

func (c *Card) logf(format string, args ...any) {
	if c.Log != nil {
		c.Log(format, args...)
	}
}

// SetNotify implements Notifier.
func (c *Card) SetNotify(f func() error) {
	c.mu.Lock()
	c.notify = f
	c.mu.Unlock()
}

// setState records a state change and signals it with the card's MSI. c.mu is not held.
func (c *Card) setState(st uint32, gen int) {
	c.mu.Lock()
	if gen != c.gen {
		c.mu.Unlock()
		return
	}
	c.state = st
	c.events++
	f := c.notify
	c.mu.Unlock()
	sent := f != nil && f() == nil
	c.logf("card state %s (MSI sent: %v)", cardStateName(st), sent)
}

func cardStateName(s uint32) string {
	return [...]string{"empty", "starting", "ready", "failed", "stopped"}[min(s, 4)]
}

// Attach implements Attacher: the card is inserted into a slot; it waits for slot power.
func (c *Card) Attach() {
	c.mu.Lock()
	c.gen++
	c.state, c.events, c.phases, c.started = CardEmpty, 0, nil, false
	c.mu.Unlock()
	c.logf("card inserted; waiting for the firmware to power the slot and enumerate the card")
}

// MemoryEnabled implements MemoryEnabler: the firmware enumerated the card, so it starts.
func (c *Card) MemoryEnabled(on bool) {
	c.mu.Lock()
	if !on || c.started {
		c.mu.Unlock()
		return
	}
	c.started = true
	c.gen++
	gen := c.gen
	c.state = CardStarting
	c.mu.Unlock()
	c.logf("the firmware enabled the card (slot powered, card enumerated): starting")
	c.start(gen)
}

func (c *Card) start(gen int) {
	if c.SelfTest != nil {
		ps, err := c.SelfTest()
		for _, p := range ps {
			c.logf("[rtl cycles] insertion: +%-6d cycle %-8d %s", p.Delta, p.Cycle, p.Name)
		}
		c.mu.Lock()
		c.phases = ps
		c.mu.Unlock()
		if err != nil {
			c.logf("self-test failed: %v", err)
			c.setState(CardFailed, gen)
			return
		}
	}
	if len(c.Cmd) == 0 {
		c.setState(CardReady, gen)
		return
	}
	cmd := exec.Command(c.Cmd[0], c.Cmd[1:]...)
	cmd.Env = append(os.Environ(), c.Env...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		c.logf("card firmware: %v", err)
		c.setState(CardFailed, gen)
		return
	}
	exited := make(chan struct{})
	c.mu.Lock()
	c.proc, c.exited = cmd, exited
	c.mu.Unlock()
	c.logf("card firmware started: pid %d: %s", cmd.Process.Pid, strings.Join(c.Cmd, " "))
	go func() {
		err := cmd.Wait()
		close(exited)
		c.mu.Lock()
		st := c.state
		c.mu.Unlock()
		if st != CardStopped {
			c.logf("card firmware exited: %v", err)
			c.setState(CardFailed, gen)
		}
	}()
	go func() {
		if c.waitReady(exited) {
			c.setState(CardReady, gen)
		}
	}()
}

func (c *Card) waitReady(exited chan struct{}) bool {
	kind, arg, _ := strings.Cut(c.Ready, ":")
	if kind == "delay" {
		d, _ := time.ParseDuration(arg)
		select {
		case <-time.After(d):
			return true
		case <-exited:
			return false
		}
	}
	for i := 0; i < 600; i++ {
		select {
		case <-exited:
			return false
		default:
		}
		switch kind {
		case "tcp", "unix":
			if conn, err := net.DialTimeout(kind, arg, 200*time.Millisecond); err == nil {
				conn.Close()
				return true
			}
		default:
			return true
		}
		time.Sleep(100 * time.Millisecond)
	}
	return false
}

// Detach implements Attacher: the card is removed.
func (c *Card) Detach() {
	c.mu.Lock()
	c.state = CardStopped
	proc, exited := c.proc, c.exited
	c.proc = nil
	c.mu.Unlock()
	if proc != nil {
		_ = syscall.Kill(-proc.Process.Pid, syscall.SIGTERM)
		select {
		case <-exited:
		case <-time.After(5 * time.Second):
			_ = syscall.Kill(-proc.Process.Pid, syscall.SIGKILL)
			<-exited
		}
		c.logf("card firmware stopped: pid %d", proc.Process.Pid)
	}
	if len(c.Stop) > 0 {
		out, err := exec.Command(c.Stop[0], c.Stop[1:]...).CombinedOutput()
		c.logf("removal: %s: %v %s", strings.Join(c.Stop, " "), err, strings.TrimSpace(string(out)))
	}
	c.logf("card removed")
}

// Info implements Device.
func (c *Card) Info() Info {
	in := Info{Vendor: c.Vendor, Device: c.Device, SubVendor: c.Vendor, SubDevice: c.Device, Class: c.Class,
		LinkSpeed: c.LinkSpeed, LinkWidth: c.LinkWidth}
	in.BARs[0] = BAR{Size: cardBAR0}
	return in
}

func (c *Card) reg(off uint32) uint32 {
	c.mu.Lock()
	defer c.mu.Unlock()
	if off < cardWin {
		switch off {
		case 0x000:
			return uint32(c.Device)<<16 | uint32(c.Vendor)
		case 0x004:
			return c.state
		}
		return 0
	}
	w := off - cardWin
	switch {
	case w == 0x000:
		return cardMagic
	case w == 0x004:
		return c.Kind
	case w == 0x008:
		return uint32(min(len(c.phases), maxPhases))
	case w == 0x00c:
		return c.state
	case w == 0x010:
		return c.events
	case w >= 0x040 && w < 0x040+cardInfoSize:
		return packText(c.Text, int(w-0x040))
	case w >= 0x100 && w < 0x100+0x40*maxPhases:
		i, f := int((w-0x100)/0x40), (w-0x100)%0x40
		if i >= len(c.phases) {
			return 0
		}
		p := c.phases[i]
		switch {
		case f < 48:
			return packText(p.Name, int(f))
		case f == 0x30:
			return uint32(p.Cycle)
		case f == 0x34:
			return uint32(p.Cycle >> 32)
		case f == 0x38:
			return uint32(p.Delta)
		}
	}
	return 0
}

// packText returns 4 bytes of s from offset off, little endian, NUL-padded.
func packText(s string, off int) uint32 {
	var v uint32
	for k := 0; k < 4; k++ {
		if off+k < len(s) && off+k < cardInfoSize-1 {
			v |= uint32(s[off+k]) << (8 * k)
		}
	}
	return v
}

// Read implements Device.
func (c *Card) Read(bar int, off uint64, p []byte) {
	for i := 0; i < len(p); {
		word := uint32(off+uint64(i)) &^ 3
		v := c.reg(word)
		for b := (uint32(off) + uint32(i)) & 3; b < 4 && i < len(p); b++ {
			p[i] = byte(v >> (8 * b))
			i++
		}
	}
}

// Write implements Device. The card's registers are read-only.
func (c *Card) Write(bar int, off uint64, p []byte) {}

// String describes the card for logs.
func (c *Card) String() string {
	return fmt.Sprintf("card %04x:%04x class %06x", c.Vendor, c.Device, c.Class)
}

// ServeCard serves a card on a UNIX socket until SIGINT or SIGTERM; a running card firmware is
// stopped first.
func ServeCard(sock string, c *Card, what string) {
	s := &Server{Path: sock, Dev: c, Log: c.Log}
	if err := s.Listen(); err != nil {
		c.logf("%v", err)
		os.Exit(1)
	}
	c.logf("%s %04x:%04x waiting for a slot on %s", what, c.Vendor, c.Device, sock)
	go func() {
		ch := make(chan os.Signal, 1)
		signal.Notify(ch, syscall.SIGINT, syscall.SIGTERM)
		<-ch
		c.mu.Lock()
		proc := c.proc
		c.mu.Unlock()
		if proc != nil {
			c.Detach()
		}
		s.Close()
		os.Exit(0)
	}()
	err := s.Serve()
	c.logf("%v", err)
	os.Exit(1)
}
