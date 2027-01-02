// ks-vfu-gpu serves a GPU expansion card of the kube-silicon machine over vfio-user. The card is
// the Verilated expansion slot of pkg/devcard (xbus link training and discovery, gpu_card, event
// fabric). Plugging the card into the running VM (QMP device_add vfio-user-pci,bus=ks-slotN,...)
// connects QEMU to this server: the server inserts the card into the RTL slot and runs it until
// the card is enumerated, and the hot-plug phases with their RTL cycle counts appear in the card
// contract window at BAR0+0x1000, where the machine's firmware reads them. device_del
// disconnects QEMU, and the server pulls the card out of the RTL slot and logs the removal.
//
//	ks-vfu-gpu -socket /run/ks/gpu0.sock
package main

import (
	"flag"
	"log"
	"os"
	"os/signal"
	"sync"
	"syscall"

	"github.com/tym83/siliconetes/pkg/devcard"
	"github.com/tym83/siliconetes/pkg/vfu"
)

const (
	bar0Size  = 16 << 20
	bar1Size  = 16 << 20
	cardWin   = 0x1000
	cardMagic = 0x3143534b // "KSC1"
	maxPhases = 16
)

type gpuCard struct {
	node string

	mu     sync.Mutex
	fw     *devcard.Firmware
	card   *devcard.Card
	health devcard.Health
	phases []devcard.Phase
}

func (g *gpuCard) wait(kind string) (devcard.Change, bool) {
	for i := 0; i < 400; i++ {
		select {
		case c := <-g.fw.Changes:
			if c.Kind == kind {
				return c, true
			}
			log.Printf("card: %s at cycle %d [rtl cycles] %s", c.Kind, c.Cycle, c.Message)
			continue
		default:
		}
		g.fw.Advance(50)
	}
	return devcard.Change{}, false
}

func logPhases(what string, ps []devcard.Phase) {
	for _, p := range ps {
		log.Printf("[rtl cycles] %s: +%-6d cycle %-8d %s", what, p.Delta, p.Cycle, p.Name)
	}
}

// Attach: QEMU connected, the card is being inserted into a slot of the machine.
func (g *gpuCard) Attach() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.fw = devcard.NewFirmware(g.node)
	g.fw.Advance(100)
	at := g.fw.Inject(devcard.FiInsert, 0)
	log.Printf("card inserted into the RTL slot at cycle %d [rtl cycles]", at)
	c, ok := g.wait("added")
	if !ok {
		log.Printf("card: no ADDED descriptor within 20000 cycles")
		return
	}
	g.card, g.health, g.phases = c.Card, c.Health, c.Phases
	d := c.Card.Desc
	log.Printf("card added: %s %04x:%04x class %06x, %d MiB, %d MIG slices, enumeration %d cycles [rtl cycles]",
		c.Card.Product, d.Vendor, d.Device, d.ClassCode, c.Card.MemoryMiB, c.Card.MIGSlices, c.Card.EnumCycles)
	logPhases("hot-plug", c.Phases)
}

// Detach: QEMU disconnected after device_del, the card leaves the slot.
func (g *gpuCard) Detach() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.fw == nil {
		return
	}
	at := g.fw.Inject(devcard.FiRemove, 0)
	log.Printf("card pulled from the RTL slot at cycle %d [rtl cycles]", at)
	if c, ok := g.wait("removed"); ok {
		log.Printf("card removed: %s", c.Message)
		logPhases("removal", c.Phases)
	}
	g.fw.Close()
	g.fw, g.card, g.phases = nil, nil, nil
}

func (g *gpuCard) Info() vfu.Info {
	g.mu.Lock()
	defer g.mu.Unlock()
	in := vfu.Info{Vendor: 0x10de, Device: 0x2330, Class: 0x030200, LinkSpeed: 5, LinkWidth: 16}
	if g.card != nil {
		d := g.card.Desc
		in.Vendor, in.Device, in.Class, in.Revision = uint16(d.Vendor), uint16(d.Device), d.ClassCode, uint8(d.Revision)
		if g.card.LinkSpeed != 0 {
			in.LinkSpeed, in.LinkWidth = uint8(g.card.LinkSpeed), uint8(g.card.LinkWidth)
		}
	}
	in.SubVendor, in.SubDevice = in.Vendor, in.Device
	in.BARs[0] = vfu.BAR{Size: bar0Size}
	in.BARs[1] = vfu.BAR{Size: bar1Size, Prefetch: true}
	return in
}

func (g *gpuCard) reg(off uint32) uint32 {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.card == nil {
		return 0xffffffff
	}
	c, h := g.card, g.health
	if off >= cardWin && off < cardWin+0x1000 {
		w := off - cardWin
		switch {
		case w == 0x000:
			return cardMagic
		case w == 0x004:
			return c.Desc.Class
		case w == 0x008:
			return uint32(min(len(g.phases), maxPhases))
		case w >= 0x100 && w < 0x100+0x40*maxPhases:
			i, f := int((w-0x100)/0x40), (w-0x100)%0x40
			if i >= len(g.phases) {
				return 0
			}
			p := g.phases[i]
			switch {
			case f < 48:
				var v uint32
				for k := uint32(0); k < 4; k++ {
					if int(f+k) < len(p.Name) && f+k < 48 {
						v |= uint32(p.Name[f+k]) << (8 * k)
					}
				}
				return v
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
	switch off {
	case devcard.RegArchID:
		return c.ArchID
	case devcard.RegMemSizeMB:
		return c.MemoryMiB
	case devcard.RegMIGSlices:
		return c.MIGSlices
	case devcard.RegMIGProf:
		return c.MIGProfile
	case devcard.RegTemp:
		return h.TempC
	case devcard.RegECCSBE:
		return h.SBE
	case devcard.RegECCDBE:
		return h.DBE
	case devcard.RegXid:
		return h.Xid
	case devcard.RegStatus:
		return h.Status
	}
	return 0
}

func (g *gpuCard) Read(bar int, off uint64, p []byte) {
	if bar != 0 {
		for i := range p {
			p[i] = 0
		}
		return
	}
	for i := 0; i < len(p); {
		word := uint32(off+uint64(i)) &^ 3
		v := g.reg(word)
		for b := (uint32(off) + uint32(i)) & 3; b < 4 && i < len(p); b++ {
			p[i] = byte(v >> (8 * b))
			i++
		}
	}
}

func (g *gpuCard) Write(bar int, off uint64, p []byte) {}

func main() {
	sock := flag.String("socket", "/tmp/ks-gpu0.sock", "vfio-user socket")
	node := flag.String("node", "kube-silicon", "node name used for the card UUID")
	flag.Parse()
	log.SetFlags(log.Ldate | log.Ltime | log.Lmicroseconds | log.LUTC)
	log.SetPrefix("ks-vfu-gpu: ")
	g := &gpuCard{node: *node}
	s := &vfu.Server{Path: *sock, Dev: g, Log: log.Printf}
	if err := s.Listen(); err != nil {
		log.Fatal(err)
	}
	log.Printf("GPU card (Verilated xbus + gpu_card + evt_fabric) waiting for a slot on %s", *sock)
	go func() {
		ch := make(chan os.Signal, 1)
		signal.Notify(ch, syscall.SIGINT, syscall.SIGTERM)
		<-ch
		s.Close()
		os.Exit(0)
	}()
	log.Fatal(s.Serve())
}
