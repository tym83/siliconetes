#!/usr/bin/env python3
"""Generate sim/netpol/vectors.txt for netpol_card and its reference model.

Every line has 8 hex fields: <op> <a> <b> <c> <d> <e> <f> <g>
  op 0  program rule: idx en dst src src_any dport proto 0
  op 1  packet:       src dst dport proto exp_allow exp_hit exp_rule
  op 2  check counter: idx expected_value 0 0 0 0 0
  op 3  clear all counters
Packets on consecutive lines are sent back to back, one per clock.
"""
import os, random

R = 16
TCP, UDP = 6, 17
# Cilium-style identities (1 = host, 2 = world are Cilium's reserved ids)
HOST, WORLD, FRONTEND, BACKEND, DB, MONITORING, DNS, BATCH = 1, 2, 100, 200, 300, 400, 500, 600
IDS = [HOST, WORLD, FRONTEND, BACKEND, DB, MONITORING, DNS, BATCH, 700]
PORTS = [53, 80, 443, 5432, 8080, 9090, 9187, 22, 0x1F90]

class Model:
    def __init__(self):
        self.rules = [None] * R
        self.cnt = [0] * (R + 2)

    def verdict(self, src, dst, dport, proto):
        selected, first = False, None
        for i, r in enumerate(self.rules):
            if not r or not r["en"] or r["dst"] != dst:
                continue
            selected = True
            if (r["any"] or r["src"] == src) and r["dport"] in (0, dport) and r["proto"] in (0, proto):
                if first is None:
                    first = i
        if first is not None:
            self.cnt[first] += 1
            return 1, 1, first
        self.cnt[R if selected else R + 1] += 1
        return (0 if selected else 1), 0, 0

def main():
    rnd = random.Random(7)
    m = Model()
    out = []

    def rule(idx, dst, src, dport, proto, any_src=0, en=1):
        m.rules[idx] = dict(en=en, dst=dst, src=src, any=any_src, dport=dport, proto=proto)
        out.append("0 %x %x %x %x %x %x %x" % (idx, en, dst, src, any_src, dport, proto))

    def packets(n, pool=None):
        for _ in range(n):
            if pool and rnd.random() < 0.6:
                src, dst, dport, proto = rnd.choice(pool)
            else:
                src, dst = rnd.choice(IDS), rnd.choice(IDS)
                dport, proto = rnd.choice(PORTS), rnd.choice([TCP, UDP, 1])
            a, h, r = m.verdict(src, dst, dport, proto)
            out.append("1 %x %x %x %x %x %x %x" % (src, dst, dport, proto, a, h, r))

    def check_counters():
        for i, v in enumerate(m.cnt):
            out.append("2 %x %x 0 0 0 0 0" % (i, v))

    # clear the whole table first (entries without reset must be defined)
    for i in range(R):
        rule(i, 0, 0, 0, 0, 0, en=0)
    # policy set 1: a three-tier application
    rule(0, BACKEND, FRONTEND, 8080, TCP)          # frontend -> backend:8080/TCP
    rule(1, DB, BACKEND, 5432, TCP)                # backend -> db:5432/TCP
    rule(2, DB, MONITORING, 9187, TCP)             # monitoring -> db exporter
    rule(3, FRONTEND, WORLD, 443, TCP)             # world -> frontend:443
    rule(4, FRONTEND, WORLD, 80, TCP)
    rule(5, DNS, 0, 53, UDP, any_src=1)            # anyone -> dns:53/UDP
    rule(6, DNS, 0, 53, TCP, any_src=1)
    rule(7, BACKEND, MONITORING, 0, 0)             # monitoring -> backend, any port/proto
    rule(8, BACKEND, FRONTEND, 0, TCP)             # shadowed by rule 0 for port 8080
    allowed = [(FRONTEND, BACKEND, 8080, TCP), (BACKEND, DB, 5432, TCP), (MONITORING, DB, 9187, TCP),
               (WORLD, FRONTEND, 443, TCP), (BATCH, DNS, 53, UDP), (DB, DNS, 53, TCP),
               (MONITORING, BACKEND, 22, UDP), (FRONTEND, BACKEND, 9090, TCP),
               (FRONTEND, DB, 5432, TCP), (WORLD, BACKEND, 8080, TCP), (BATCH, 700, 22, TCP)]
    packets(400, allowed)
    check_counters()
    # policy change: the db policy is deleted for monitoring, frontend policies removed
    out.append("3 0 0 0 0 0 0 0"); m.cnt = [0] * (R + 2)
    rule(2, 0, 0, 0, 0, 0, en=0)
    rule(3, 0, 0, 0, 0, 0, en=0)
    rule(4, 0, 0, 0, 0, 0, en=0)                   # frontend is now selected by nothing: default allow
    rule(9, BATCH, BACKEND, 0x1F90, 0)             # backend -> batch:8080 any proto
    packets(400, allowed + [(BACKEND, BATCH, 0x1F90, UDP)])
    check_counters()
    with open(os.path.join(os.path.dirname(os.path.abspath(__file__)), "vectors.txt"), "w") as f:
        f.write("\n".join(out) + "\n")
    npk = sum(1 for l in out if l.startswith("1 "))
    nallow = sum(1 for l in out if l.startswith("1 ") and l.split()[5] == "1")
    print("lines=%d packets=%d allowed=%d denied=%d" % (len(out), npk, nallow, npk - nallow))

if __name__ == "__main__":
    main()
