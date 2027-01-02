#!/usr/bin/env python3
"""Vectors for scan_filter: real 8 KB heap pages built by pgmodel.build_page.

Line types (hex fields):
  0 <word addr> <64-bit word>          backdoor write of the page buffer (little-endian words)
  1 <snap_xmin> <snap_xmax> <xcnt> <ovf> <xip 256b> <cur_xid> <cur_cid> <nterm> <term_off 52b>
    <term_w8 4b> <term_op 12b> <term_val 256b> <first> <last> <nexp> <name id>   start a scan
  2 <off> <kind> <res> <xid>           expected outputs of the scan, in order
"""
import os, random, struct, sys
sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), '..'))
from pgmodel import *  # noqa

rng = random.Random(8192)
HERE = os.path.dirname(os.path.abspath(__file__))
lines, summary = [], []
OPS = {'=': 0, '<>': 1, '<': 2, '<=': 3, '>': 4, '>=': 5}


def rand_header(base):
    """A tuple header drawn from the states a live table goes through."""
    kind = rng.random()
    if kind < 0.45:   # committed insert, hinted, live
        return base - rng.randint(50, 100), 0, 0, XMIN_COMMITTED | XMAX_INVALID
    if kind < 0.60:   # committed insert, not yet hinted
        return base - rng.randint(1, 100), 0, 0, XMAX_INVALID
    if kind < 0.70:   # deleted by a committed xact, hinted
        return base - 90, base - rng.randint(50, 80), 0, XMIN_COMMITTED | XMAX_COMMITTED
    if kind < 0.78:   # deleted by an in-progress xact
        return base - 90, base + rng.randint(0, 3), 0, XMIN_COMMITTED
    if kind < 0.86:   # inserted by an in-progress xact
        return base + rng.randint(0, 3), 0, 0, XMAX_INVALID
    if kind < 0.92:   # inserted by our own xact
        return base + 5, 0, rng.randint(0, 3), XMAX_INVALID
    if kind < 0.96:   # aborted insert, hinted
        return base - 20, 0, 0, XMIN_INVALID | XMAX_INVALID
    return base - 90, base - 10, 0, XMIN_COMMITTED   # deleted, xmax status unknown


def emit_page(page):
    for a in range(1024):
        w = struct.unpack_from('<Q', page, 8 * a)[0]
        lines.append('0 %03x %016x' % (a, w))


def emit_scan(name, page, s, ovf, terms, first=1, last=0xFFFF):
    exp = scan_model(page, s, ovf, terms, first, last)
    xip = (s.xip + [0] * NXIP)[:NXIP]
    toff = w8 = op = val = 0
    for k, (o, w, p, v) in enumerate(terms):
        toff |= o << (13 * k)
        w8 |= w << k
        op |= p << (3 * k)
        val |= (v & 0xFFFFFFFFFFFFFFFF) << (64 * k)
    lines.append('1 %08x %08x %02x %x %s %08x %08x %x %013x %x %03x %064x %04x %04x %04x %x' % (
        s.xmin, s.xmax, len(s.xip), int(ovf), ''.join('%08x' % x for x in reversed(xip)),
        s.cur_xid, s.cur_cid, len(terms), toff, w8, op, val, first, last, len(exp), len(summary)))
    for (o, k, r, x) in exp:
        lines.append('2 %04x %x %x %08x' % (o, k, r, x))
    summary.append('%-40s lps=%d expected_out=%d' % (name, len(parse_page(page)), len(exp)))


base = 1000
snap = Snapshot(base, base + 4, [base, base + 1, base + 3], base + 5, 2)

# 1. full page of (id int4): one row per line pointer
cols = ['int4']
tups = []
while True:
    x = rand_header(base)
    t = form_tuple(cols, [rng.randint(-1000, 1000)], *x, ctid=(0, len(tups) + 1))
    try:
        build_page(tups + [t])
    except AssertionError:
        break
    tups.append(t)
p1 = build_page(tups)
emit_page(p1)
emit_scan('int4 full page, no predicate', p1, snap, False, [])
emit_scan('int4 full page, id > 0', p1, snap, False, [(0, 0, OPS['>'], 0)])
emit_scan('int4 full page, id >= -100 AND id < 100', p1, snap, False,
          [(0, 0, OPS['>='], -100), (0, 0, OPS['<'], 100)])
emit_scan('int4 full page, id = 7 (xip overflow)', p1, snap, True, [(0, 0, OPS['='], 7)])
emit_scan('int4 resubmit of one tuple (off 5)', p1, snap, False, [(0, 0, OPS['<>'], 3)], 5, 5)

# 2. mixed table (a int8, b int4, c text, d bool) with NULLs, unused and dead slots
cols = ['int8', 'int4', 'text', 'bool']
tups, dead = [], set()
for i in range(90):
    if rng.random() < 0.05:
        tups.append(None)
        continue
    vals = [rng.randint(-2**40, 2**40), rng.randint(-50, 50), 'row %d' % i * rng.randint(1, 3), rng.random() < 0.5]
    if rng.random() < 0.1:
        vals[rng.randrange(4)] = None
    if rng.random() < 0.05:
        dead.add(i)
    tups.append(form_tuple(cols, vals, *rand_header(base), ctid=(0, i + 1)))
p2 = build_page(tups, dead)
emit_page(p2)
emit_scan('mixed: a > 0 AND b <= 10', p2, snap, False, [(0, 1, OPS['>'], 0), (8, 0, OPS['<='], 10)])
emit_scan('mixed: b = 3 (cur_xid 0, read-only)', p2, Snapshot(base, base + 4, [base + 1], 0, 0), False,
          [(8, 0, OPS['='], 3)])
emit_scan('mixed: four terms', p2, snap, False, [(0, 1, OPS['>='], -2**39), (0, 1, OPS['<'], 2**39),
                                                 (8, 0, OPS['>'], -40), (8, 0, OPS['<>'], 0)])
# 3. empty page
p3 = build_page([])
emit_page(p3)
emit_scan('empty page', p3, snap, False, [(0, 0, OPS['='], 1)])

open(os.path.join(HERE, 'vectors.txt'), 'w').write('\n'.join(lines) + '\n')
print('\n'.join(summary))
