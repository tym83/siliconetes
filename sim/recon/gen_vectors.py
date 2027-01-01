#!/usr/bin/env python3
"""Reference model and stimulus for rtl/recon/reconciler.sv.

vectors.txt, one transaction per line, 7 hex fields:
  0 tbl idx vld key spec rep   table write (tbl 0 desired, 1 observed)
  1 nexp double 0 0 0 0        kick (double=1: two kicks back to back, expect two passes)
  2 op key spec arg 0 0        expected action, in order, follows its kick
"""
import os, random

N, RW = 16, 16
CREATE, UPDATE, SCALE, DELETE = 1, 2, 3, 4

class Model:
    def __init__(self):
        self.t = [[None] * N, [None] * N]   # entries: (key, spec, rep) or None

    def reconcile(self):
        des, obs = self.t
        def find(tbl, key):
            for e in tbl:
                if e is not None and e[0] == key:
                    return e
            return None
        acts = []
        for d in des:
            if d is None:
                continue
            o = find(obs, d[0])
            if o is None:
                acts.append((CREATE, d[0], d[1], d[2]))
                continue
            if d[1] != o[1]:
                acts.append((UPDATE, d[0], d[1], 0))
            if d[2] != o[2]:
                acts.append((SCALE, d[0], d[1], (d[2] - o[2]) & 0xFFFFFFFF))
        for o in obs:
            if o is not None and find(des, o[0]) is None:
                acts.append((DELETE, o[0], o[1], 0))
        return acts

class Gen:
    def __init__(self):
        self.m, self.lines, self.stats = Model(), [], {}

    def write(self, tbl, idx, e):
        self.m.t[tbl][idx] = e
        k, s, r = e if e else (0, 0, 0)
        self.lines.append((0, tbl, idx, int(e is not None), k, s, r))

    def kick(self, double=0):
        acts = self.m.reconcile()
        self.lines.append((1, len(acts), double, 0, 0, 0, 0))
        for _ in range(2 if double else 1):
            for a in acts:
                self.lines.append((2,) + a + (0, 0))
                self.stats[a[0]] = self.stats.get(a[0], 0) + 1
        return acts

    def apply(self, acts):
        """The world (controllers, kubelets) carries out the actions; observed catches up."""
        des, obs = self.m.t
        for op, key, spec, arg in acts:
            if op == DELETE:
                i = next(i for i, e in enumerate(obs) if e and e[0] == key)
                self.write(1, i, None)
            elif op == CREATE:
                i = next(i for i, e in enumerate(obs) if e is None)
                self.write(1, i, (key, spec, arg))
            else:
                i = next(i for i, e in enumerate(obs) if e and e[0] == key)
                k, s, r = obs[i]
                if op == UPDATE:
                    s = spec
                else:
                    r = (r + arg) & 0xFFFF
                self.write(1, i, (k, s, r))

def main():
    rnd = random.Random(20270101)
    g = Gen()
    assert g.kick() == []                                     # empty tables: nothing to do
    objs = [(0x1000 + i * 0x11111, 0xA0000000 + i, i + 1) for i in range(6)]
    for i, o in enumerate(objs):
        g.write(0, i, o)
    acts = g.kick()                                           # fresh cluster: six CREATE
    assert [a[0] for a in acts] == [CREATE] * 6
    g.apply(acts)
    assert g.kick() == []                                     # converged: idempotent
    assert g.kick(double=1) == []                             # coalesced double kick, still nothing
    # Drift: kubectl edit, manual scale, orphan object, object deleted behind our back.
    des, obs = g.m.t
    i0 = next(i for i, e in enumerate(obs) if e and e[0] == objs[0][0])
    g.write(1, i0, (objs[0][0], 0xDEADBEEF, objs[0][2]))     # spec drift -> UPDATE
    i1 = next(i for i, e in enumerate(obs) if e and e[0] == objs[1][0])
    g.write(1, i1, (objs[1][0], objs[1][1], 9))               # replicas 9 instead of 2 -> SCALE -7
    i2 = next(i for i, e in enumerate(obs) if e and e[0] == objs[2][0])
    g.write(1, i2, None)                                      # deleted -> CREATE
    g.write(1, 15, (0xBAD0BAD0, 0x1234, 1))                   # orphan -> DELETE
    i3 = next(i for i, e in enumerate(obs) if e and e[0] == objs[3][0])
    g.write(1, i3, (objs[3][0], 0x0, 0))                      # spec and replicas -> UPDATE + SCALE
    g.write(0, 5, (objs[5][0], objs[5][1], 20))               # user scales up -> SCALE +14
    acts = g.kick()
    assert sorted(a[0] for a in acts) == [CREATE, UPDATE, UPDATE, SCALE, SCALE, SCALE, DELETE]
    g.kick(double=1)                                          # level-triggered: same actions, two passes
    g.apply(acts)
    assert g.kick() == []
    # Random drift rounds, tables filled up to N entries.
    for rnd_i in range(40):
        des, obs = g.m.t
        for _ in range(rnd.randint(1, 6)):
            tbl, idx = rnd.randint(0, 1), rnd.randrange(N)
            c = rnd.random()
            if c < 0.2:
                g.write(tbl, idx, None)
            else:
                pool = [e[0] for e in g.m.t[1 - tbl] if e] or [rnd.getrandbits(32)]
                key = rnd.choice(pool) if c < 0.7 else rnd.getrandbits(32)
                if any(e and e[0] == key for j, e in enumerate(g.m.t[tbl]) if j != idx):
                    continue                                  # keep keys unique per table
                g.write(tbl, idx, (key, rnd.getrandbits(32) if rnd.random() < 0.5 else 7, rnd.randint(0, 5)))
        acts = g.kick()
        if sum(e is None for e in g.m.t[1]) >= sum(a[0] == CREATE for a in acts):
            g.apply(acts)
            assert g.kick() == []
    here = os.path.dirname(os.path.abspath(__file__))
    with open(os.path.join(here, "vectors.txt"), "w") as f:
        for l in g.lines:
            f.write(" ".join("%x" % v for v in l) + "\n")
    print("lines=%d kicks=%d actions=%s" % (len(g.lines), sum(l[0] == 1 for l in g.lines), g.stats))

if __name__ == "__main__":
    main()
