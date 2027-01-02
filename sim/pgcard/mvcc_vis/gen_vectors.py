#!/usr/bin/env python3
"""Vectors for mvcc_vis: random and directed tuple/snapshot cases.

Each line: snap_xmin snap_xmax xcnt overflow xip(8 x 32 bit, xip[0] lowest) cur_xid cur_cid
           t_xmin t_xmax t_cid t_infomask exp_res exp_xid   (hex)
Also checks that fast path + firmware loop equals the full HeapTupleSatisfiesMVCC.
"""
import copy, os, random, sys
sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), '..'))
from pgmodel import *  # noqa

rng = random.Random(19)
BITS = [HASNULL, COMBOCID, XMAX_EXCL_LOCK, XMAX_LOCK_ONLY, XMAX_KEYSHR_LOCK, XMIN_COMMITTED,
        XMIN_INVALID, XMAX_COMMITTED, XMAX_INVALID, XMAX_IS_MULTI, MOVED_OFF]


def rand_case():
    base = rng.choice([100, 1000, 0x7FFFFFF0, 0xFFFFFFF0, 5])
    xmin = base
    xmax = (base + rng.randint(0, 12)) & 0xFFFFFFFF
    if xmax < 3:
        xmax += 3
    rngxids = [((xmin + i) & 0xFFFFFFFF) for i in range(0, 14)]
    rngxids = [x if x >= 3 else x + 3 for x in rngxids]
    inprog = [x for x in rngxids if not precedes(x, xmin) and precedes(x, xmax)]
    xcnt = rng.randint(0, min(len(inprog), 10))
    xip = rng.sample(inprog, xcnt) if xcnt else []
    overflow = len(xip) > NXIP or rng.random() < 0.05
    cur = rng.choice([0] + inprog + [xmax]) if rng.random() < 0.6 else 0
    if cur in xip:
        xip.remove(cur)
    curcid = rng.randint(0, 4)
    pick = lambda: rng.choice(rngxids + [1, 2, (xmin - 5) & 0xFFFFFFFF, (xmax + 3) & 0xFFFFFFFF, cur or 7])
    im = 0
    for b in BITS:
        if rng.random() < 0.25:
            im |= b
    t = Tuple(pick(), pick() if rng.random() < 0.8 else 0, rng.randint(0, 5), im)
    s = Snapshot(xmin, xmax, xip, cur, curcid)
    return s, t, overflow


def line(s, t, overflow, res, xid):
    xip = (s.xip + [0] * NXIP)[:NXIP]
    xipw = ''.join('%08x' % x for x in reversed(xip))
    return '%08x %08x %02x %x %s %08x %08x %08x %08x %08x %04x %x %08x' % (
        s.xmin, s.xmax, min(len(s.xip), 255), int(overflow), xipw, s.cur_xid, s.cur_cid,
        t.xmin, t.xmax, t.cid, t.infomask, res, xid)


def main():
    out, stats, checked = [], [0] * 5, 0
    for _ in range(4000):
        s, t, ovf = rand_case()
        res, xid = fast_path(t, s, ovf)
        stats[res] += 1
        out.append(line(s, t, ovf, res, xid))
        # firmware loop equivalence (no multixact: the model has no multi members)
        if not (t.infomask & (XMAX_IS_MULTI | MOVED_OFF | MOVED_IN)):
            clog = {}
            for x in {t.xmin, t.xmax}:
                clog[x] = rng.random() < 0.6
            a, b = copy.deepcopy(t), copy.deepcopy(t)
            va = satisfies_mvcc(a, s, clog)
            vb = firmware_resolve(b, s, clog, ovf)
            assert va == vb, (vars(s), vars(t))
            checked += 1
    with open(os.path.join(os.path.dirname(os.path.abspath(__file__)), 'vectors.txt'), 'w') as f:
        f.write('\n'.join(out) + '\n')
    names = ['INVISIBLE', 'VISIBLE', 'CLOG_XMIN', 'CLOG_XMAX', 'SLOW']
    print('vectors=%d ' % len(out) + ' '.join('%s=%d' % (n, c) for n, c in zip(names, stats)))
    print('firmware loop (fast path + pg_xact + hint bits + resubmit) == full HeapTupleSatisfiesMVCC on %d cases' % checked)


main()
