"""Load KiCad symbol libraries and extract pin geometry."""
import os
from sexp import parse, find, find1

# KiCad 10 symbol libraries: $SYMDIR, else a local copy next to the generator, else the system install
_LOCAL = os.path.join(os.path.dirname(__file__), '..', 'lib')
LIBDIR = os.environ.get('SYMDIR') or (_LOCAL if os.path.exists(os.path.join(_LOCAL, 'Device.kicad_sym')) else '/usr/share/kicad/symbols')
_cache = {}


def lib(name):
    if name not in _cache:
        with open(os.path.join(LIBDIR, name + '.kicad_sym')) as f:
            t = parse(f.read())
        _cache[name] = {s[1]: s for s in find(t, 'symbol')}
    return _cache[name]


def symbol(libid):
    """Return (resolved_libid, sexp) following 'extends' to the base symbol."""
    ln, sn = libid.split(':')
    s = lib(ln)[sn]
    ext = find1(s, 'extends')
    if ext:
        return symbol(ln + ':' + ext[1])
    return libid, s


def pins(libid):
    """List of dict(unit, num, name, type, x, y, angle, length, hidden)."""
    _, s = symbol(libid)
    out = []
    base = s[1]
    for sub in find(s, 'symbol'):
        nm = sub[1]
        parts = nm[len(base) + 1:].split('_')
        unit, style = int(parts[0]), int(parts[1])
        if style not in (0, 1):
            continue
        for p in find(sub, 'pin'):
            at = find1(p, 'at')
            ln = find1(p, 'length')
            name = find1(p, 'name')[1]
            num = find1(p, 'number')[1]
            hidden = any(x == 'hide' for x in p) or (find1(p, 'hide') is not None and find1(p, 'hide')[1] == 'yes')
            out.append(dict(unit=unit, num=num, name=name, type=str(p[1]), x=float(at[1]), y=float(at[2]),
                            angle=int(float(at[3])) if len(at) > 3 else 0, length=float(ln[1]), hidden=hidden))
    return out


def units(libid):
    return sorted({p['unit'] for p in pins(libid)} - {0}) or [1]


def bbox(libid, unit):
    ps = [p for p in pins(libid) if p['unit'] in (0, unit)]
    xs = [p['x'] for p in ps] or [0]
    ys = [p['y'] for p in ps] or [0]
    return min(xs), min(ys), max(xs), max(ys)
