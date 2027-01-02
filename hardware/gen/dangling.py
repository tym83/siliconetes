"""Remove dangling track stubs and vias that KiCad's DRC reports. An item is removed only if the number of
unconnected items does not grow, so the cleanup never breaks a connection."""
import json, os, subprocess, sys
import pcbnew as P

pcb = sys.argv[1]
TMP = '/tmp/dang-%d.json' % os.getpid()
subprocess.run(['kicad-cli', 'pcb', 'drc', '--format', 'json', '-o', TMP, pcb],
               stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
d = json.load(open(TMP))
ids = {i['uuid'] for v in d['violations'] if v['type'] in ('track_dangling', 'via_dangling') for i in v['items']}
b = P.LoadBoard(pcb)
b.BuildConnectivity()
base = b.GetConnectivity().GetUnconnectedCount(True)
items = {t.m_Uuid.AsString(): t for t in b.Tracks()}


def trim(t):
    """Shorten a track whose end overhangs a T-junction: try each end, cut it back to the farthest point
    on the segment where another item of the net touches, keep the cut if connectivity is unchanged."""
    net, layer = t.GetNetCode(), t.GetLayer()
    a, e = t.GetStart(), t.GetEnd()
    pts = []
    for o in b.Tracks():
        if o.GetNetCode() != net or o.m_Uuid.AsString() == t.m_Uuid.AsString():
            continue
        if o.GetClass() == 'PCB_VIA':
            if o.IsOnLayer(layer):
                pts.append(o.GetPosition())
        elif o.GetLayer() == layer:
            pts += [o.GetStart(), o.GetEnd()]
    for pad in b.GetPads():
        if pad.GetNetCode() == net and pad.IsOnLayer(layer):
            pts.append(pad.GetPosition())
    on = [q for q in pts if t.HitTest(q, 1000) and q != a and q != e]
    for keep, move in ((a, 'end'), (e, 'start')):
        if not on:
            break
        far = max(on, key=lambda q: (q - keep).EuclideanNorm())
        old = t.GetEnd() if move == 'end' else t.GetStart()
        (t.SetEnd if move == 'end' else t.SetStart)(far)
        b.BuildConnectivity()
        if b.GetConnectivity().GetUnconnectedCount(True) <= base:
            return True
        (t.SetEnd if move == 'end' else t.SetStart)(old)
        b.BuildConnectivity()
    return False
removed = kept = trimmed = 0
for u in ids:
    t = items.get(u)
    if t is None:
        continue
    b.Remove(t)
    b.BuildConnectivity()
    if b.GetConnectivity().GetUnconnectedCount(True) > base:
        b.Add(t)
        b.BuildConnectivity()
        if t.GetClass() != 'PCB_VIA' and trim(t):
            trimmed += 1
        else:
            kept += 1
    else:
        removed += 1
P.ZONE_FILLER(b).Fill(b.Zones())
b.Save(pcb)
print('dangling candidates %d: removed %d, trimmed %d, kept %d; unconnected %d' % (len(ids), removed, trimmed, kept, base))
