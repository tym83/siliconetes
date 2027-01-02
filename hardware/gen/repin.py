"""Apply pin swaps from an updated schematic to a routed board without re-routing it: every pad takes the
net that the new KiCad netlist gives it, tracks and vias of nets whose pads changed are removed (Freerouting
then routes only those nets again from the board's existing copper)."""
import sys
import pcbnew as P
from pcb import load_netlist

pcb, netfile = sys.argv[1], sys.argv[2]
b = P.LoadBoard(pcb)
nl = load_netlist(netfile)
changed = set()
for f in b.GetFootprints():
    for pad in f.Pads():
        want = nl.get((f.GetReference(), pad.GetNumber()))
        if want is None:
            continue
        have = pad.GetNetname()
        if have != want:
            ni = b.FindNet(want)
            if ni is None:
                ni = P.NETINFO_ITEM(b, want)
                b.Add(ni)
            changed |= {have, want}
            pad.SetNet(ni)
            print('%s.%s: %s -> %s' % (f.GetReference(), pad.GetNumber(), have, want))
dead = [t for t in b.Tracks() if t.GetNetname() in changed]
for t in dead:
    b.Remove(t)
P.ZONE_FILLER(b).Fill(b.Zones())
b.Save(pcb)
print('nets changed: %s; removed %d tracks/vias' % (sorted(changed), len(dead)))
