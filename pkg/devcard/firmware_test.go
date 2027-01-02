package devcard

import "testing"

func next(t *testing.T, f *Firmware, kind string) Change {
	t.Helper()
	for i := 0; i < 100; i++ {
		select {
		case c := <-f.Changes:
			if c.Kind == kind {
				return c
			}
			t.Logf("skip %s %s", c.Kind, c.Message)
			continue
		default:
		}
		f.Advance(100)
	}
	t.Fatalf("no %s change", kind)
	return Change{}
}

func TestHotPlugFaultUnplug(t *testing.T) {
	f := NewFirmware("node-a")
	defer f.Close()
	f.Advance(50)
	f.Inject(FiInsert, 0)
	c := next(t, f, "added")
	for _, p := range c.Phases {
		t.Logf("+%4d %s", p.Delta, p.Name)
	}
	card := c.Card
	t.Logf("card %+v", *card)
	if card.Desc.Vendor != 0x10DE || card.Desc.Device != 0x2330 || card.MemoryMiB != 81920 || card.MIGSlices != 7 {
		t.Fatalf("bad card %+v", card.Desc)
	}
	if card.Desc.Class != 7 || len(card.Desc.Groups) != 2 || card.Desc.Groups[0].String() != "resource.k8s.io v1beta1..v1" {
		t.Fatalf("bad contract %+v", card.Desc.Groups)
	}
	if card.LinkSpeed != 5 || card.LinkWidth != 16 {
		t.Fatalf("link %d x%d", card.LinkSpeed, card.LinkWidth)
	}
	n, cyc, err := f.SetMIG(1)
	if err != nil || n != 7 {
		t.Fatalf("MIG: %d %v", n, err)
	}
	t.Logf("MIG 1g.10gb: %d instances in %d cycles", n, cyc)
	f.SetMIG(0)

	f.Inject(FiTempRamp, 93)
	h := next(t, f, "health")
	t.Logf("health %+v conds %+v", h.Health, h.Health.Conditions())
	// the ramp continues: slowdown first, then shutdown via the poll
	for i := 0; i < 20; i++ {
		f.Advance(100)
		f.Poll()
	}
	_, hh, _ := f.Snapshot()
	conds := hh.Conditions()
	if len(conds) == 0 || conds[0].Effect != "NoExecute" {
		t.Fatalf("want thermal shutdown NoExecute, got %+v (%+v)", conds, hh)
	}
	f.Repair()
	for i := 0; i < 20; i++ {
		f.Advance(100)
		f.Poll()
	}
	if _, hh, _ = f.Snapshot(); len(hh.Conditions()) != 0 {
		t.Fatalf("not repaired: %+v", hh)
	}
	f.Inject(FiECCStorm, 0x8000|3)
	for i := 0; i < 5; i++ {
		f.Advance(100)
	}
	_, hh, _ = f.Snapshot()
	t.Logf("ECC: %+v %+v", hh, hh.Conditions())
	if c := hh.Conditions(); len(c) != 1 || c[0].Key != "gpu.siliconetes.io/ecc-uncorrectable" {
		t.Fatalf("want ecc-uncorrectable, got %+v", c)
	}

	f.Inject(FiRemove, 0)
	r := next(t, f, "removed")
	for _, p := range r.Phases {
		t.Logf("+%4d %s", p.Delta, p.Name)
	}
	f.Inject(FiInsert, 0)
	next(t, f, "added")
	f.Inject(FiOffBus, 0)
	h = next(t, f, "health")
	t.Logf("off bus: %+v", h.Health.Conditions())
	r = next(t, f, "removed")
	for _, p := range r.Phases {
		t.Logf("+%4d %s", p.Delta, p.Name)
	}
}
