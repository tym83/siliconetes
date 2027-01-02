"""Board metrics for the README table: copper layers, outline size, tracks, vias, footprints."""
import json, sys
import pcbnew as P
out = {}
for path in sys.argv[1:]:
    b = P.LoadBoard(path)
    bb = b.GetBoardEdgesBoundingBox()
    tr = [t for t in b.Tracks() if t.GetClass() != 'PCB_VIA']
    vias = [t for t in b.Tracks() if t.GetClass() == 'PCB_VIA']
    out[path.split('/')[-1].replace('.kicad_pcb', '')] = dict(
        layers=b.GetCopperLayerCount(), width_mm=round(P.ToMM(bb.GetWidth()), 2), height_mm=round(P.ToMM(bb.GetHeight()), 2),
        tracks=len(tr), track_length_m=round(sum(P.ToMM(t.GetLength()) for t in tr) / 1000, 2), vias=len(vias),
        footprints=len(b.GetFootprints()))
print(json.dumps(out, indent=1))
