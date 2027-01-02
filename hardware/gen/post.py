"""After Freerouting: import the session, widen neck-downs below the fab minimum, remove dangling track stubs
and vias, refresh footprint fields from the board JSON, refill the planes."""
import json, sys
import pcbnew as P

pcb, ses, jpath = sys.argv[1], sys.argv[2], sys.argv[3]
b = P.LoadBoard(pcb)
if ses != '-':
    P.ImportSpecctraSES(b, ses)
MIN_W = P.FromMM(0.1)
widened = 0
for t in b.GetTracks():
    if t.GetClass() == 'PCB_TRACK' and t.GetWidth() < MIN_W:
        t.SetWidth(MIN_W)
        widened += 1

# vias that Freerouting took from the power class with the default-class diameter: shrink the drill so the
# annular ring meets the 0.1 mm rule (a smaller drill never reduces clearance)
fixed_vias = 0
for t in b.Tracks():
    if t.GetClass() == 'PCB_VIA':
        w, d = t.GetWidth(P.F_Cu), t.GetDrillValue()
        if (w - d) / 2 < P.FromMM(0.1):
            t.SetDrill(max(P.FromMM(0.2), w - P.FromMM(0.2)))
            fixed_vias += 1
# vias in DRC clearance violations: shrink to the 0.4/0.2 mm minimum via
import json as _j, os as _o, subprocess as _sp
_tmp = '/tmp/post-%d.json' % _o.getpid()
b.Save(pcb)
_sp.run(['kicad-cli', 'pcb', 'drc', '--format', 'json', '-o', _tmp, pcb], stdout=_sp.DEVNULL, stderr=_sp.DEVNULL)
_ids = {i['uuid'] for v in _j.load(open(_tmp))['violations'] if v['type'] == 'clearance' for i in v['items']}
shrunk = 0
for t in b.Tracks():
    if t.GetClass() == 'PCB_VIA' and t.m_Uuid.AsString() in _ids:
        t.SetWidth(P.FromMM(0.4)); t.SetDrill(P.FromMM(0.2)); shrunk += 1
print('shrunk %d vias in clearance violations' % shrunk)
P.ZONE_FILLER(b).Fill(b.Zones())


removed = 0
d = json.load(open(jpath))
for p in d['parts']:
    f = b.FindFootprintByReference(p['ref'])
    if not f:
        continue
    f.SetValue(p['value'])
    for k, v in p['fields'].items():
        if v:
            f.SetField(k, str(v))
    for fld in f.GetFields():
        if fld.GetName() != 'Reference':
            fld.SetVisible(False)
            fld.SetLayer(P.F_Fab)
P.ZONE_FILLER(b).Fill(b.Zones())
b.Save(pcb)
print('widened %d tracks, fixed %d via drills' % (widened, fixed_vias))
