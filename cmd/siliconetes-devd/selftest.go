package main

import (
	"fmt"

	"github.com/tym83/siliconetes/pkg/devcard"
)

// cmdSelftest runs the hot-plug scenario on the Verilated slot without a cluster and prints the
// exact cycle of every phase and the DRA devices the firmware would publish.
func cmdSelftest(args []string) error {
	fw := devcard.NewFirmware("selftest-node")
	defer fw.Close()
	wait := func(kind string) (devcard.Change, error) {
		for i := 0; i < 200; i++ {
			select {
			case c := <-fw.Changes:
				if c.Kind == kind {
					return c, nil
				}
				fmt.Printf("  (%s at cycle %d: %s)\n", c.Kind, c.Cycle, c.Message)
				continue
			default:
			}
			fw.Advance(50)
		}
		return devcard.Change{}, fmt.Errorf("no %s", kind)
	}
	phases := func(c devcard.Change) {
		for _, p := range c.Phases {
			fmt.Printf("  +%-5d cycle %-6d %s\n", p.Delta, p.Cycle, p.Name)
		}
	}
	fw.Advance(100)
	fmt.Println("== plug: insertion of the H100 into empty slot 0")
	fw.Inject(devcard.FiInsert, 0)
	c, err := wait("added")
	if err != nil {
		return err
	}
	phases(c)
	card := c.Card
	d := card.Desc
	fmt.Printf("  descriptor beats: % 08x\n", d.Raw)
	fmt.Printf("  vendor 0x%04x device 0x%04x class 0x%06x rev 0x%02x, BAR0 %d MiB, BAR1 %d MiB, capabilities % 02x\n",
		d.Vendor, d.Device, d.ClassCode, d.Revision, d.BARSize[0]>>20, d.BARSize[1]>>20, d.CapIDs)
	fmt.Printf("  card contract: function class %s, firmware %d.%d, API groups %v\n",
		devcard.ClassName(d.Class), d.FWVersion>>8, d.FWVersion&0xFF, d.Groups)
	fmt.Printf("  firmware: BAR0 at 0x%08x, BAR1 at 0x%08x, link speed code %d width x%d, ARCH_ID 0x%08x, %d MiB, %d MIG slices, %d cycles\n",
		card.BARBase[0], card.BARBase[1], card.LinkSpeed, card.LinkWidth, card.ArchID, card.MemoryMiB, card.MIGSlices, card.EnumCycles)
	fmt.Printf("  telemetry: %+v\n", c.Health)
	pub := &Publisher{node: "selftest-node", pool: "selftest-node", partitions: true}
	devs, counters := pub.Devices(card)
	fmt.Printf("  DRA devices (%d), counter set %s:\n", len(devs), counters[0].Name)
	for _, dv := range devs {
		cc := dv.ConsumesCounters[0].Counters
		s, m := cc["slices"], cc["memory"]
		fmt.Printf("    %-24s type=%s consumes slices=%s memory=%s\n", dv.Name, *dv.Attributes["type"].StringValue,
			s.Value.String(), m.Value.String())
	}

	fmt.Println("== MIG repartition through BAR0 (as PrepareResourceClaims does for a MIG device)")
	for _, prof := range []uint32{1, 2, 3, 0} {
		n, cyc, err := fw.SetMIG(prof)
		fmt.Printf("  profile %d: %d instances, %d cycles, err=%v\n", prof, n, cyc, err)
	}

	for _, f := range []struct {
		name    string
		op, arg uint32
	}{
		{"thermal ramp to 93 C", devcard.FiTempRamp, 93},
		{"ECC: 8 corrected errors then an uncorrectable one", devcard.FiECCStorm, 0x8000 | 8},
		{"Xid 31 (memory page fault)", devcard.FiXid, 31},
	} {
		fmt.Printf("== fault: %s\n", f.name)
		at := fw.Inject(f.op, f.arg)
		h, err := wait("health")
		if err != nil {
			return err
		}
		fmt.Printf("  %s at +%d cycles: temp=%d sbe=%d dbe=%d xid=%d status=0x%02x\n",
			h.Message, h.Cycle-at, h.Health.TempC, h.Health.SBE, h.Health.DBE, h.Health.Xid, h.Health.Status)
		for i := 0; i < 10; i++ {
			fw.Advance(50)
			fw.Poll()
		}
		_, hh, _ := fw.Snapshot()
		fmt.Printf("  conditions after settling: %+v\n", hh.Conditions())
		fw.Repair()
		for i := 0; i < 10; i++ {
			fw.Advance(50)
			fw.Poll()
		}
		for len(fw.Changes) > 0 {
			<-fw.Changes
		}
		_, hh, _ = fw.Snapshot()
		fmt.Printf("  after repair: %+v\n", hh.Conditions())
	}

	fmt.Println("== unplug: surprise removal (PRSNT# released)")
	fw.Inject(devcard.FiRemove, 0)
	if c, err = wait("removed"); err != nil {
		return err
	}
	phases(c)

	fmt.Println("== plug again, then the card falls off the bus (electrical idle, presence kept)")
	fw.Inject(devcard.FiInsert, 0)
	if c, err = wait("added"); err != nil {
		return err
	}
	fmt.Printf("  re-added at +%d cycles\n", c.Phases[len(c.Phases)-1].Delta)
	at := fw.Inject(devcard.FiOffBus, 0)
	if h, err := wait("health"); err == nil {
		fmt.Printf("  %s at +%d cycles: conditions %+v\n", h.Message, h.Cycle-at, h.Health.Conditions())
	}
	if c, err = wait("removed"); err != nil {
		return err
	}
	phases(c)
	fmt.Println("PASS")
	return nil
}
