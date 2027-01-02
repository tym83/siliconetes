"""Build a .kicad_pcb from the board JSON: footprints, nets, placement by block, outline, stackup, planes.
Runs inside the KiCad container (pcbnew Python module)."""
import json, os, sys
import pcbnew as P

FPDIR = '/usr/share/kicad/footprints'
MM = P.FromMM


def load_fp(fpid, prj):
    lib, name = fpid.split(':')
    path = os.path.join(FPDIR, lib + '.pretty')
    if not os.path.isdir(path):
        path = os.path.join(prj, '..', 'lib', lib + '.pretty')
    f = P.FootprintLoad(path, name)
    assert f, fpid
    f.SetFPID(P.LIB_ID(lib, name))
    return f


def court(f):
    try:
        f.BuildCourtyardCaches()
    except Exception:
        pass
    bb = None
    for layer in (P.F_CrtYd, P.B_CrtYd):
        try:
            c = f.GetCourtyard(layer)
            if c.OutlineCount():
                b = c.BBox()
                bb = b if bb is None else bb.Merge(b) or bb
        except Exception:
            pass
    if bb is None:
        bb = f.GetBoundingBox(False)
    return bb


def load_netlist(path):
    import sys as _s
    _s.path.insert(0, os.path.dirname(__file__))
    from sexp import parse, find, find1
    t = parse(open(path).read())
    m = {}
    for n in find(find1(t, 'nets'), 'net'):
        name = find1(n, 'name')[1]
        for nd in find(n, 'node'):
            m[(find1(nd, 'ref')[1], find1(nd, 'pin')[1])] = name
    return m


def main(jpath, out):
    d = json.load(open(jpath))
    L = d['layout']
    prj = os.path.dirname(os.path.abspath(out))
    b = P.BOARD()
    nl = L.get('layers', 6)
    b.SetCopperLayerCount(nl)
    ds = b.GetDesignSettings()
    ds.m_MinClearance = MM(0.1)
    ds.m_TrackMinWidth = MM(0.1)
    ds.m_ViasMinSize = MM(0.4)
    ds.m_MinThroughDrill = MM(0.2) if hasattr(ds, 'm_MinThroughDrill') else None
    ds.m_CopperEdgeClearance = MM(0.3)
    ds.m_HoleClearance = MM(0.2)
    ds.m_SilkClearance = 0
    ds.m_CopperEdgeClearance = MM(0.3)
    ns = ds.m_NetSettings
    dc = ns.GetDefaultNetclass()
    dc.SetClearance(MM(0.1)); dc.SetTrackWidth(MM(0.127)); dc.SetViaDiameter(MM(0.45)); dc.SetViaDrill(MM(0.2))
    pw = P.NETCLASS('PWR')
    pw.SetClearance(MM(0.15)); pw.SetTrackWidth(MM(L.get('pwr_width', 0.5))); pw.SetViaDiameter(MM(0.6)); pw.SetViaDrill(MM(0.3))
    ns.SetNetclass('PWR', pw)
    pwr_nets = L.get('pwr_nets', [])
    for n in pwr_nets:
        ns.SetNetclassPatternAssignment('/' + n, 'PWR')
    # layer names / types for the plane layers
    planes = L.get('planes', [])
    for pl in planes:
        lid = b.GetLayerID(pl['layer'])
        b.SetLayerType(lid, P.LT_POWER)

    nets = {}
    def rawnet(n):
        if n not in nets:
            ni = P.NETINFO_ITEM(b, n)
            b.Add(ni)
            nets[n] = ni
        return nets[n]

    def net(n):
        n = '/' + n
        if n not in nets:
            ni = P.NETINFO_ITEM(b, n)
            b.Add(ni)
            nets[n] = ni
        return nets[n]

    netmap = load_netlist(jpath.replace('.json', '.net'))
    W, H = L['w'], L['h']
    fixed = L.get('fixed', {})
    groups = L.get('groups', {})
    placed = {}
    fps = {}
    for p in d['parts']:
        f = load_fp(p['fp'], prj)
        f.SetReference(p['ref'])
        f.SetValue(p['value'])
        for k, v in p['fields'].items():
            if v:
                f.SetField(k, str(v))
        f.SetPath(P.KIID_PATH('/' + p.get('uuid1', p['uuid'])))
        f.SetSheetname('Root') if False else None
        for pad in f.Pads():
            n = pad.GetNumber()
            k = (p['ref'], n)
            if k in netmap:
                pad.SetNet(rawnet(netmap[k]))
                if n in p['pins']:
                    assert netmap[k] == '/' + p['pins'][n], (k, netmap[k], p['pins'][n])
        # references go to the fabrication layer; silkscreen keeps outlines only
        r = f.Reference()
        r.SetLayer(P.F_Fab)
        r.SetTextSize(P.VECTOR2I(MM(0.5), MM(0.5)))
        r.SetTextThickness(MM(0.08))
        f.Value().SetVisible(False)
        for fld in f.GetFields():
            if fld.GetName() != 'Reference':
                fld.SetVisible(False)
                fld.SetLayer(P.F_Fab)
        f.SetExcludedFromBOM(not p.get('bom', True))
        f.SetExcludedFromPosFiles(not p.get('bom', True))
        b.Add(f)
        fps[p['ref']] = (f, p)

    # fixed placements first
    for ref, (x, y, rot, side) in fixed.items():
        f, p = fps[ref]
        if side == 'B':
            f.Flip(f.GetPosition(), P.FLIP_DIRECTION_TOP_BOTTOM if hasattr(P, 'FLIP_DIRECTION_TOP_BOTTOM') else False)
        f.SetOrientationDegrees(rot)
        f.SetPosition(P.VECTOR2I(MM(x), MM(y)))
        placed[ref] = True

    # shelf packing per group
    report = []
    spill = L.get('spill', [])
    for gname, g in groups.items():
        rects = [list(r) for r in g['rects']]
        side = g.get('side', 'F')
        rot = g.get('rot', 0)
        items = [(fps[r][0], fps[r][1]) for r in fps if fps[r][1]['group'] == gname and r not in placed
                 and (fps[r][1]['side'] == side or g.get('force_side'))]
        items += [(fps[r][0], fps[r][1]) for r in fps if fps[r][1]['group'] == gname and r not in placed
                  and fps[r][1]['side'] != side and not g.get('force_side')]
        sizes = []
        for f, p in items:
            s = p['side'] if not g.get('force_side') else side
            if s == 'B':
                f.Flip(f.GetPosition(), P.FLIP_DIRECTION_TOP_BOTTOM if hasattr(P, 'FLIP_DIRECTION_TOP_BOTTOM') else False)
            f.SetOrientationDegrees(rot)
            bb = court(f)
            sizes.append((P.ToMM(bb.GetWidth()) + 0.5, P.ToMM(bb.GetHeight()) + 0.5, f, p, bb))
        sizes.sort(key=lambda s: -s[1] * 1000 - s[0])
        ri, cx, cy, rowh = 0, None, None, 0
        allr = rects + [list(r) for r in spill]
        for w, h, f, p, bb in sizes:
            while True:
                if ri >= len(allr):
                    report.append('OVERFLOW %s %s' % (gname, p['ref']))
                    break
                rx, ry, rw, rh = allr[ri]
                if cx is None:
                    cx, cy, rowh = rx, ry, 0
                if cx + w > rx + rw + 1e-6:
                    cx, cy, rowh = rx, cy + rowh, 0
                if cy + h > ry + rh + 1e-6 or w > rw + 1e-6:
                    ri += 1
                    cx = None
                    continue
                # position so that the courtyard's top-left lands at (cx, cy)
                pos = f.GetPosition()
                offx = P.ToMM(pos.x - bb.GetX())
                offy = P.ToMM(pos.y - bb.GetY())
                f.SetPosition(P.VECTOR2I(MM(cx + offx + 0.25), MM(cy + offy + 0.25)))
                cx += w
                rowh = max(rowh, h)
                placed[p['ref']] = True
                break
        # consume the used part of the spill rectangle so the next group does not overlap it
        if ri >= len(rects) and ri < len(allr) and cx is not None:
            k = ri - len(rects)
            sx, sy, sw, sh = spill[k]
            used = cy + rowh - sy
            spill[k] = [sx, sy + used + 0.5, sw, sh - used - 0.5]
    missing = [r for r in fps if r not in placed]
    report += ['UNPLACED ' + r for r in missing]

    # outline
    def seg(a, c):
        s = P.PCB_SHAPE(b)
        s.SetShape(P.SHAPE_T_SEGMENT)
        s.SetStart(P.VECTOR2I(MM(a[0]), MM(a[1])))
        s.SetEnd(P.VECTOR2I(MM(c[0]), MM(c[1])))
        s.SetLayer(P.Edge_Cuts)
        s.SetWidth(MM(0.1))
        b.Add(s)
    tab = L.get('edge_tab')      # [x_left, x_right] where the card-edge footprint draws its own tab
    pts = [(0, 0), (W, 0), (W, H)]
    if tab:
        seg((0, 0), (W, 0)); seg((W, 0), (W, H)); seg((W, H), (tab[1], H)); seg((tab[0], H), (0, H)); seg((0, H), (0, 0))
    else:
        seg((0, 0), (W, 0)); seg((W, 0), (W, H)); seg((W, H), (0, H)); seg((0, H), (0, 0))

    # planes
    for pl in planes:
        z = P.ZONE(b)
        z.SetLayer(b.GetLayerID(pl['layer']))
        z.SetNet(net(pl['net']))
        x0, y0, x1, y1 = pl.get('rect', [0.6, 0.6, W - 0.6, H - 0.6])
        o = z.Outline()
        o.NewOutline()
        for (x, y) in ((x0, y0), (x1, y0), (x1, y1), (x0, y1)):
            o.Append(MM(x), MM(y))
        z.SetLocalClearance(MM(0.2))
        z.SetMinThickness(MM(0.15))
        z.SetPadConnection(P.ZONE_CONNECTION_FULL)
        z.SetAssignedPriority(pl.get('prio', 0))
        b.Add(z)
    P.ZONE_FILLER(b).Fill(b.Zones())
    b.Save(out)
    print('\n'.join(report) or 'placement ok')


if __name__ == '__main__':
    main(sys.argv[1], sys.argv[2])
