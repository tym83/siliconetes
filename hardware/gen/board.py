"""Board description: parts, pin-to-net maps, schematic writer and JSON export for the PCB step."""
import json, uuid, math, collections
import libs
from passives import P as PASSIVE
from sexp import Sym, dump, find, find1, q

S = Sym


def uid(*k):
    return str(uuid.uuid5(uuid.NAMESPACE_URL, 'kube-silicon/' + '/'.join(map(str, k))))


class Part:
    def __init__(self, ref, lib, fp, value, pins, group, fields, side='F', dnp=False):
        self.ref, self.lib, self.fp, self.value = ref, lib, fp, value
        self.pins = dict(pins)
        self.group, self.fields, self.side, self.dnp = group, fields, side, dnp


class Board:
    def __init__(self, name, title, rev='A'):
        self.name, self.title, self.rev = name, title, rev
        self.parts = []
        self.count = collections.Counter()
        self.groups = collections.OrderedDict()
        self.meta = {}

    # ---- parts -------------------------------------------------------------
    def add(self, prefix, lib, fp, value, pins, group, side='F', ref=None, **fields):
        if ref is None:
            self.count[prefix] += 1
            ref = '%s%d' % (prefix, self.count[prefix])
        resolved, _ = libs.symbol(lib)
        known = {p['num'] for p in libs.pins(resolved)}
        for n in pins:
            assert n in known, '%s: pin %s not in %s' % (ref, n, lib)
        p = Part(ref, resolved, fp, value, pins, group, fields, side)
        self.parts.append(p)
        self.groups.setdefault(group, None)
        return ref

    def R(self, value, a, b, group, side='F', size='0402', **kw):
        f = dict(MPN='generic %s %s 1%%' % (size, value), Manufacturer='any (e.g. UNI-ROYAL)', Assembly='hand (fine tip)',
                 LCSC=PASSIVE.get(('R', size, value), ''))
        f.update(kw)
        return self.add('R', 'Device:R', 'Resistor_SMD:R_%s_%sMetric' % (size, {'0402': '1005', '0603': '1608', '0805': '2012'}[size]),
                        value, {'1': a, '2': b}, group, side, **f)

    def C(self, value, a, b, group, side='F', size='0402', **kw):
        f = dict(MPN='generic %s %s X5R/X7R' % (size, value), Manufacturer='any (e.g. Samsung)', Assembly='hand (fine tip)',
                 LCSC=PASSIVE.get(('C', size, value), ''))
        f.update(kw)
        return self.add('C', 'Device:C', 'Capacitor_SMD:C_%s_%sMetric' % (size, {'0402': '1005', '0603': '1608', '0805': '2012', '1206': '3216'}[size]),
                        value, {'1': a, '2': b}, group, side, **f)

    def nets(self):
        s = set()
        for p in self.parts:
            s.update(p.pins.values())
        return sorted(s)

    def check(self):
        cnt = collections.Counter()
        for p in self.parts:
            for n in set(p.pins.values()):
                cnt[n] += 1
        single = [n for n, c in cnt.items() if c < 2 and sum(1 for p in self.parts for v in p.pins.values() if v == n) < 2]
        return single

    # ---- export ------------------------------------------------------------
    def to_json(self, path, layout):
        d = dict(name=self.name, title=self.title, rev=self.rev, layout=layout, meta=self.meta,
                 parts=[dict(ref=p.ref, lib=p.lib, fp=p.fp, value=p.value, pins=p.pins, group=p.group,
                             side=p.side, fields=p.fields, bom=p.fields.get('Assembly') != '-', uuid=uid(self.name, p.ref, 'u', libs.units(p.lib)[0])) for p in self.parts])
        with open(path, 'w') as f:
            json.dump(d, f, indent=1)

    # ---- schematic ---------------------------------------------------------
    def write_sch(self, path):
        root = uid(self.name, 'root')
        used = collections.OrderedDict()
        for p in self.parts:
            used[p.lib] = True
        # power flags: nets with power_in pins but without a power_out pin
        drive = collections.defaultdict(set)
        for p in self.parts:
            pl = {x['num']: x for x in libs.pins(p.lib)}
            for n, net in p.pins.items():
                drive[net].add(pl[n]['type'])
        flags = [n for n, t in drive.items() if 'power_in' in t and 'power_out' not in t]
        if flags:
            used['power:PWR_FLAG'] = True
        libsyms = []
        for lid in used:
            _, s = libs.symbol(lid)
            s2 = list(s)
            s2[1] = lid
            s2 = [x for x in s2 if not (isinstance(x, list) and x and x[0] == 'extends')]
            libsyms.append(s2)

        insts = []  # (part, unit)
        for p in self.parts:
            for u in libs.units(p.lib):
                insts.append((p, u))
        for i, n in enumerate(sorted(flags)):
            insts.append((Part('#FLG%02d' % (i + 1), 'power:PWR_FLAG', '', 'PWR_FLAG', {'1': n}, '~flags', {}), 1))

        items = []
        G = 2.54
        x0, y0, W = 25.4, 30.48, 1100.0
        cx, cy, rowh = x0, y0, 0.0
        lastgroup = None
        for p, u in insts:
            pins = [x for x in libs.pins(p.lib) if x['unit'] in (0, u)]
            lab = max([len(p.pins.get(x['num'], '')) for x in pins] + [2]) * 1.0 + 3
            xs = [x['x'] for x in pins] or [0]
            ys = [-x['y'] for x in pins] or [0]
            bx0, bx1 = min(xs) - lab, max(xs) + lab
            by0, by1 = min(ys) - 10.16, max(ys) + 7.62
            w, h = bx1 - bx0, by1 - by0
            if p.group != lastgroup:
                cx, cy, rowh = x0, cy + rowh + (15.24 if lastgroup is not None else 0), 0
                items.append([S('text'), 'Block: ' + p.group, [S('exclude_from_sim'), S('no')], [S('at'), cx, cy - 5.08, 0],
                              [S('effects'), [S('font'), [S('size'), 2.54, 2.54], [S('bold'), S('yes')]], [S('justify'), S('left'), S('bottom')]],
                              [S('uuid'), uid(self.name, 'grp', p.group)]])
                lastgroup = p.group
            if cx + w > W:
                cx, cy, rowh = x0, cy + rowh + 5.08, 0
            X = round((cx - bx0) / G) * G
            Y = round((cy - by0) / G) * G
            cx += w + 7.62
            rowh = max(rowh, h)
            isflag = p.ref.startswith('#')
            nobom = isflag or p.fields.get('Assembly') == '-'
            props = [[S('property'), 'Reference', p.ref, [S('at'), X + bx0 + lab, Y + by0 + 2.54, 0],
                      [S('effects'), [S('font'), [S('size'), 1.27, 1.27]], [S('justify'), S('left')]] + ([[S('hide'), S('yes')]] if isflag else [])],
                     [S('property'), 'Value', p.value, [S('at'), X + bx0 + lab, Y + by0 + 5.08, 0],
                      [S('effects'), [S('font'), [S('size'), 1.27, 1.27]], [S('justify'), S('left')]]],
                     [S('property'), 'Footprint', p.fp, [S('at'), X, Y, 0], [S('effects'), [S('font'), [S('size'), 1.27, 1.27]], [S('hide'), S('yes')]]],
                     [S('property'), 'Datasheet', '', [S('at'), X, Y, 0], [S('effects'), [S('font'), [S('size'), 1.27, 1.27]], [S('hide'), S('yes')]]]]
            for k, v in p.fields.items():
                props.append([S('property'), k, str(v), [S('at'), X, Y, 0], [S('effects'), [S('font'), [S('size'), 1.27, 1.27]], [S('hide'), S('yes')]]])
            sym = [S('symbol'), [S('lib_id'), p.lib], [S('at'), X, Y, 0], [S('unit'), u],
                   [S('exclude_from_sim'), S('no')], [S('in_bom'), S('no') if nobom else S('yes')],
                   [S('on_board'), S('no') if isflag else S('yes')], [S('dnp'), S('no')],
                   [S('uuid'), uid(self.name, p.ref, 'u', u)]] + props
            for x in pins:
                sym.append([S('pin'), x['num'], [S('uuid'), uid(self.name, p.ref, 'pin', x['num'])]])
            sym.append([S('instances'), [S('project'), self.name, [S('path'), '/' + root, [S('reference'), p.ref], [S('unit'), u]]]])
            items.append(sym)
            # labels / no-connects per pin location
            seen = {}
            for x in sorted(pins, key=lambda x: p.pins.get(x['num']) is None):
                px, py = X + x['x'], Y - x['y']
                key = (round(px, 3), round(py, 3))
                net = p.pins.get(x['num'])
                if key in seen:
                    assert seen[key] == net or net is None, (p.ref, x['num'], net, seen[key])
                    continue
                seen[key] = net
                a = x['angle'] % 360
                ang = {0: 180, 180: 0, 90: 270, 270: 90}[a]
                just = {0: 'left', 180: 'right', 90: 'left', 270: 'right'}[ang]
                if net:
                    items.append([S('label'), net, [S('at'), px, py, ang], [S('fields_autoplaced'), S('yes')],
                                  [S('effects'), [S('font'), [S('size'), 1.27, 1.27]], [S('justify'), S(just), S('bottom')]],
                                  [S('uuid'), uid(self.name, p.ref, 'lbl', x['num'])]])
                elif x['type'] != 'no_connect':
                    items.append([S('no_connect'), [S('at'), px, py], [S('uuid'), uid(self.name, p.ref, 'nc', x['num'])]])
        # stacked pins with a net must also not carry a no-connect: handled by the seen map (first wins)
        H = cy + rowh + 30
        doc = [S('kicad_sch'), [S('version'), 20231120], [S('generator'), 'ks_gen'], [S('generator_version'), '1.0'],
               [S('uuid'), root], [S('paper'), 'User', W + 30, round(H, 1)],
               [S('title_block'), [S('title'), self.title], [S('rev'), self.rev], [S('company'), 'kube-silicon (siliconetes), Apache-2.0'],
                [S('comment'), 1, 'Generated by hardware/gen from the board description; edit the generator, not this file.']],
               [S('lib_symbols')] + libsyms] + items + [[S('sheet_instances'), [S('path'), '/', [S('page'), '1']]],
                                                       [S('embedded_fonts'), S('no')]]
        with open(path, 'w') as f:
            f.write(dump(doc) + '\n')
        return flags
