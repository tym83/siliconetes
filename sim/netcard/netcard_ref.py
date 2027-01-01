#!/usr/bin/env python3
"""Reference model, firmware table compiler and stimulus for rtl/netcard.

  python3 netcard_ref.py                  writes vectors.txt
  python3 netcard_ref.py --analyze trace.out
      load-balancing analysis of the RTL trace: distribution over backends,
      flow stickiness, movement after an endpoint removal.

vectors.txt, one transaction per line, 12 hex fields (unused fields are 0):
  0 tbl addr data                               programming write
  1 src dst proto sport dport now verdict dst dport misc ids
                                                header and the expected result;
        misc = fl_expected<<16 | svc_hit<<12 | aff_hit<<8 | svc<<4 | ep, ids = src_id<<16 | dst_id
  2 addr value                                  counter read and expected value
  4 fl_ready                                    flow-log consumer ready on/off
"""
import hashlib, ipaddress, os, sys, zlib

S, E, M, A, I, R, FL = 4, 4, 64, 16, 16, 16, 8
SW, EW, AW = 2, 2, 4
TCP, UDP = 6, 17
WORLD = 2
T_SVC, T_EP, T_MAGLEV, T_IDENT, T_RULE, T_AFF_FLUSH = 0, 1, 2, 3, 4, 5

def ip(s):
    return int(ipaddress.IPv4Address(s))

# ---------------------------------------------------------------- firmware side
def maglev_perm(name):
    h = hashlib.sha256(name.encode()).digest()
    offset = int.from_bytes(h[0:4], "big") % M
    skip = (int.from_bytes(h[4:8], "big") % (M // 2)) * 2 + 1   # odd, so coprime with M = 2^k
    return [(offset + j * skip) % M for j in range(M)]

def maglev_build(backends):
    """Classic Maglev population. backends: list of (endpoint index, name)."""
    table = [None] * M
    if not backends:
        return [0] * M
    perms = {b: maglev_perm(n) for b, n in backends}
    nxt = {b: 0 for b, _ in backends}
    filled = 0
    while filled < M:
        for b, _ in backends:
            while table[perms[b][nxt[b]]] is not None:
                nxt[b] += 1
            table[perms[b][nxt[b]]] = b
            nxt[b] += 1
            filled += 1
            if filled == M:
                break
    return table

def maglev_remove(table, dead, alive):
    """Minimal-disruption removal: only the dead endpoint's slots are refilled,
    round robin over the survivors, each taking its next preferred free slot."""
    table = list(table)
    freed = {s for s, b in enumerate(table) if b == dead}
    for s in freed:
        table[s] = None
    perms = {b: maglev_perm(n) for b, n in alive}
    nxt = {b: 0 for b, _ in alive}
    while any(t is None for t in table):
        for b, _ in alive:
            while nxt[b] < M and table[perms[b][nxt[b]]] is not None:
                nxt[b] += 1
            if nxt[b] < M:
                table[perms[b][nxt[b]]] = b
            if all(t is not None for t in table):
                break
    return table

# ---------------------------------------------------------------- datapath model
class Card:
    def __init__(self):
        self.svc = [dict(vld=0, vip=0, port=0, proto=0, aff=0, tmo=0) for _ in range(S)]
        self.ep = [dict(rdy=0, ip=0, port=0) for _ in range(S * E)]
        self.mg = [0] * (S * M)
        self.ident = [dict(vld=0, ip=0, id=0, ing=0, egr=0) for _ in range(I)]
        self.rule = [dict(vld=0, egr=0, subj=0, peer=0, proto=0, lo=0, hi=0) for _ in range(R)]
        self.aff = [dict(vld=0, svc=0, cli=0, ep=0, ts=0) for _ in range(A)]
        self.c_rule, self.c_svc = [0] * R, [0] * S
        self.c_fwd = self.c_dpol = self.c_dnobe = self.c_lost = 0
        self.fl_ready, self.fl_fill = 1, 0

    def prog(self, tbl, addr, d):
        f = lambda lo, w: (d >> lo) & ((1 << w) - 1)
        if tbl == T_SVC:
            self.svc[addr] = dict(vld=f(0, 1), vip=f(1, 32), port=f(33, 16), proto=f(49, 8), aff=f(57, 1), tmo=f(58, 16))
        elif tbl == T_EP:
            self.ep[addr] = dict(rdy=f(0, 1), ip=f(1, 32), port=f(33, 16))
        elif tbl == T_MAGLEV:
            self.mg[addr] = f(0, EW)
        elif tbl == T_IDENT:
            self.ident[addr] = dict(vld=f(0, 1), ip=f(1, 32), id=f(33, 16), ing=f(49, 1), egr=f(50, 1))
        elif tbl == T_RULE:
            self.rule[addr] = dict(vld=f(0, 1), egr=f(1, 1), subj=f(2, 16), peer=f(18, 16), proto=f(34, 8), lo=f(42, 16), hi=f(58, 16))
        elif tbl == T_AFF_FLUSH:
            for a in self.aff:
                a["vld"] = 0

    def lookup_id(self, addr):
        for e in self.ident:
            if e["vld"] and e["ip"] == addr:
                return e
        return dict(id=WORLD, ing=0, egr=0)

    def packet(self, src, dst, proto, sport, dport, now):
        hit, svc = 0, 0
        for k in range(S):
            s = self.svc[k]
            if s["vld"] and s["vip"] == dst and s["port"] == dport and s["proto"] == proto:
                hit, svc = 1, k
                break
        tup = src.to_bytes(4, "big") + dst.to_bytes(4, "big") + sport.to_bytes(2, "big") + dport.to_bytes(2, "big") + bytes([proto])
        slot = zlib.crc32(tup) & (M - 1)
        aidx = 0
        for k in range(32 // AW):
            aidx ^= (src >> (k * AW)) & (A - 1)
        aidx ^= svc
        sv, a = self.svc[svc], self.aff[aidx]
        ep_mg = self.mg[svc * M + slot]
        fresh = (a["vld"] and a["svc"] == svc and a["cli"] == src and ((now - a["ts"]) & 0xFFFF) <= sv["tmo"]
                 and self.ep[svc * E + a["ep"]]["rdy"])
        use = int(bool(hit and sv["aff"] and fresh))
        ep = a["ep"] if use else ep_mg
        e = self.ep[svc * E + ep]
        if hit and sv["aff"] and e["rdy"]:
            self.aff[aidx] = dict(vld=1, svc=svc, cli=src, ep=ep, ts=now)
        nobe = hit and not e["rdy"]
        ndst, ndport = (e["ip"], e["port"]) if hit else (dst, dport)
        si, di = self.lookup_id(src), self.lookup_id(ndst)
        ing = egr = None
        for k, r in enumerate(self.rule):
            if r["vld"] and r["proto"] in (0, proto) and r["lo"] <= ndport <= r["hi"]:
                if not r["egr"] and r["subj"] == di["id"] and r["peer"] in (0, si["id"]) and ing is None:
                    ing = k
                if r["egr"] and r["subj"] == si["id"] and r["peer"] in (0, di["id"]) and egr is None:
                    egr = k
        allow = (not di["ing"] or ing is not None) and (not si["egr"] or egr is not None)
        verdict = 2 if nobe else (0 if allow else 1)
        if di["ing"] and ing is not None:
            self.c_rule[ing] += 1
        if si["egr"] and egr is not None:
            self.c_rule[egr] += 1
        if hit:
            self.c_svc[svc] += 1
        if verdict == 0: self.c_fwd += 1
        elif verdict == 1: self.c_dpol += 1
        else: self.c_dnobe += 1
        fl = 1
        if not self.fl_ready:
            if self.fl_fill < FL:
                self.fl_fill += 1
            else:
                fl = 0
                self.c_lost += 1
        misc = fl << 16 | hit << 12 | use << 8 | svc << 4 | ep
        return verdict, ndst, ndport, misc, si["id"] << 16 | di["id"]

    def counters(self):
        c = {k: v for k, v in enumerate(self.c_rule)}
        c.update({0x40 + k: v for k, v in enumerate(self.c_svc)})
        c.update({0x80: self.c_fwd, 0x81: self.c_dpol, 0x82: self.c_dnobe, 0x83: self.c_lost})
        return c

# ---------------------------------------------------------------- scenario
SVC_A = dict(idx=0, vip="10.96.0.10", port=80, proto=TCP, aff=0, tmo=0,
             eps=[("10.244.1.11", 8080), ("10.244.1.12", 8080), ("10.244.1.13", 8080)])
SVC_B = dict(idx=1, vip="10.96.0.20", port=443, proto=TCP, aff=1, tmo=10,
             eps=[("10.244.2.21", 8443), ("10.244.2.22", 8443)])
SVC_C = dict(idx=2, vip="10.96.0.30", port=53, proto=UDP, aff=0, tmo=0, eps=[])
CLIENTS = ["10.244.3.%d" % i for i in range(1, 9)]
EVIL, EGRESS_POD, EXTERNAL = "10.244.3.99", "10.244.3.50", "8.8.8.8"

def flow(i):
    return (ip(CLIENTS[i % 8]), ip(SVC_A["vip"]), TCP, 20000 + i, 80)

class Gen:
    def __init__(self):
        self.card, self.lines, self.packets = Card(), [], []

    def prog(self, tbl, addr, d):
        self.card.prog(tbl, addr, d)
        self.lines.append((0, tbl, addr, d))

    def svc(self, s):
        self.prog(T_SVC, s["idx"], 1 | ip(s["vip"]) << 1 | s["port"] << 33 | s["proto"] << 49 | s["aff"] << 57 | s["tmo"] << 58)
        for e, (a, p) in enumerate(s["eps"]):
            self.prog(T_EP, s["idx"] * E + e, 1 | ip(a) << 1 | p << 33)
        table = maglev_build([(e, "%s:%d" % ep) for e, ep in enumerate(s["eps"])])
        for slot, b in enumerate(table):
            self.prog(T_MAGLEV, s["idx"] * M + slot, b)
        return table

    def ident(self, idx, addr, num, ing=0, egr=0):
        self.prog(T_IDENT, idx, 1 | ip(addr) << 1 | num << 33 | ing << 49 | egr << 50)

    def rule(self, idx, egr, subj, peer, proto, lo, hi):
        self.prog(T_RULE, idx, 1 | egr << 1 | subj << 2 | peer << 18 | proto << 34 | lo << 42 | hi << 58)

    def pkt(self, src, dst, proto, sport, dport, now=0, tag=None):
        res = self.card.packet(src, dst, proto, sport, dport, now)
        self.lines.append((1, src, dst, proto, sport, dport, now) + res)
        self.packets.append((tag, (src, dst, proto, sport, dport), res))
        return res

    def fl_ready(self, v):
        self.card.fl_ready, self.card.fl_fill = v, 0
        self.lines.append((4, v))

def scenario():
    g = Gen()
    for s in range(S):                          # firmware init: every Maglev slot written
        for slot in range(M):
            g.prog(T_MAGLEV, s * M + slot, 0)
    table_a = g.svc(SVC_A)
    g.svc(SVC_B)
    g.svc(SVC_C)
    n = 0
    for c in CLIENTS:
        g.ident(n, c, 100); n += 1
    for a, _ in SVC_A["eps"]:
        g.ident(n, a, 200, ing=1); n += 1        # app=web, selected by an ingress policy
    for a, _ in SVC_B["eps"]:
        g.ident(n, a, 300); n += 1
    g.ident(n, EVIL, 101); n += 1
    g.ident(n, EGRESS_POD, 102, egr=1)           # selected by an egress policy
    g.rule(0, 0, 200, 100, TCP, 8080, 8080)      # web: allow from app=client on 8080/TCP
    g.rule(1, 1, 102, 0, UDP, 53, 53)            # egress pod: DNS anywhere
    g.rule(2, 0, 200, 101, TCP, 9000, 9100)      # web: allow app=evil only on 9000-9100
    g.rule(3, 1, 102, 200, TCP, 8080, 8080)      # egress pod: may talk to web on 8080
    # ClusterIP with three endpoints: 1000 flows, twice.
    for p in ("pass1", "pass2"):
        for i in range(1000):
            g.pkt(*flow(i), tag=(p, i))
    # EndpointSlice update: endpoint 2 is no longer ready.
    g.prog(T_EP, SVC_A["idx"] * E + 2, 0 | ip(SVC_A["eps"][2][0]) << 1 | 8080 << 33)
    alive = [(e, "%s:%d" % SVC_A["eps"][e]) for e in (0, 1)]
    new_a = maglev_remove(table_a, 2, alive)
    for slot in range(M):
        if new_a[slot] != table_a[slot]:
            g.prog(T_MAGLEV, SVC_A["idx"] * M + slot, new_a[slot])
    for i in range(1000):
        g.pkt(*flow(i), tag=("pass3", i))
    # ClientIP session affinity, timeout 10 s.
    vip_b = ip(SVC_B["vip"])
    for now, cli, n_p in ((100, CLIENTS[4], 20), (100, CLIENTS[5], 20), (105, CLIENTS[4], 10),
                          (130, CLIENTS[4], 10), (131, CLIENTS[5], 10)):
        for k in range(n_p):
            g.pkt(ip(cli), vip_b, TCP, 40000 + now * 100 + k, 443, now, tag=("aff", (now, cli)))
    g.prog(T_AFF_FLUSH, 0, 0)
    for k in range(10):
        g.pkt(ip(CLIENTS[4]), vip_b, TCP, 50000 + k, 443, 132, tag=("aff", (132, CLIENTS[4])))
    # NetworkPolicy.
    cases = [
        (EVIL, SVC_A["vip"], TCP, 80, "deny"), (EVIL, "10.244.1.11", TCP, 9050, "allow"),
        (EVIL, "10.244.1.11", TCP, 8080, "deny"), (CLIENTS[0], "10.244.1.12", TCP, 8080, "allow"),
        (EGRESS_POD, SVC_A["vip"], TCP, 80, "deny"), (EGRESS_POD, SVC_C["vip"], UDP, 53, "nobackend"),
        (EGRESS_POD, EXTERNAL, UDP, 53, "allow"), (EGRESS_POD, EXTERNAL, TCP, 443, "deny"),
        (CLIENTS[1], EXTERNAL, TCP, 443, "allow"), (EXTERNAL, "10.244.1.11", TCP, 8080, "deny"),
        (EXTERNAL, "10.244.2.21", TCP, 8443, "allow"), (EGRESS_POD, "10.244.1.11", TCP, 8080, "deny"),
    ]
    want = {"allow": 0, "deny": 1, "nobackend": 2}
    for k, (s, d, pr, dp, w) in enumerate(cases):
        v = g.pkt(ip(s), ip(d), pr, 30000 + k, dp, 200, tag=("policy", k))[0]
        assert v == want[w], (s, d, pr, dp, w, v)
    # Flow log back-pressure: consumer stalls for a burst of 20 headers.
    g.fl_ready(0)
    for k in range(20):
        g.pkt(*flow(k), now=201, tag=("burst", k))
    g.fl_ready(1)
    for addr, val in sorted(g.card.counters().items()):
        g.lines.append((2, addr, val))
    return g

def write(g):
    here = os.path.dirname(os.path.abspath(__file__))
    with open(os.path.join(here, "vectors.txt"), "w") as f:
        for l in g.lines:
            l = tuple(l) + (0,) * (12 - len(l))
            f.write(" ".join("%x" % v for v in l) + "\n")
    c = g.card.counters()
    print("lines=%d headers=%d forwarded=%d dropped_policy=%d dropped_nobackend=%d flowlog_lost=%d"
          % (len(g.lines), len(g.packets), c[0x80], c[0x81], c[0x82], c[0x83]))

def analyze(trace):
    g = scenario()
    outs = [l.split() for l in open(trace) if l.split()[1] == "0"]
    assert len(outs) == len(g.packets), (len(outs), len(g.packets))
    rtl = {}
    for (tag, tup, res), o in zip(g.packets, outs):
        rtl[tag if tag[0] in ("pass1", "pass2", "pass3") else (tag, len(rtl))] = (int(o[3], 16), int(o[5], 16))
    names = {ip(a): a for a, _ in SVC_A["eps"]}
    dist = {}
    for i in range(1000):
        b = names[rtl[("pass1", i)][0]]
        dist[b] = dist.get(b, 0) + 1
    print("ClusterIP 10.96.0.10:80, 3 endpoints, 1000 flows (RTL trace):")
    for b in sorted(dist):
        print("  %-12s %4d flows" % (b, dist[b]))
    same = sum(rtl[("pass1", i)] == rtl[("pass2", i)] for i in range(1000))
    print("same flow, second pass, same backend: %d/1000" % same)
    moved_other = moved_dead = on_dead = 0
    dist3 = {}
    for i in range(1000):
        b1, b3 = names[rtl[("pass1", i)][0]], names[rtl[("pass3", i)][0]]
        dist3[b3] = dist3.get(b3, 0) + 1
        if b1 == "10.244.1.13":
            on_dead += 1
            moved_dead += b3 != b1
        else:
            moved_other += b3 != b1
    print("after endpoint 10.244.1.13 removal: flows of the removed endpoint moved %d/%d, "
          "flows of the other endpoints moved %d/%d" % (moved_dead, on_dead, moved_other, 1000 - on_dead))
    print("  distribution after removal: %s" % ", ".join("%s %d" % kv for kv in sorted(dist3.items())))
    # Affinity: per (now, client) group, the backends seen.
    groups = {}
    for (tag, tup, res), o in zip(g.packets, outs):
        if tag[0] == "aff":
            groups.setdefault(tag[1], []).append((int(o[3], 16), int(o[5], 16) >> 8 & 1))
    print("ClientIP affinity 10.96.0.20:443, timeout 10 s (RTL trace):")
    for (now, cli), v in groups.items():
        bes = sorted({str(ipaddress.IPv4Address(b)) for b, _ in v})
        print("  t=%3d client %-11s %2d connections -> backends %s, affinity hits %d"
              % (now, cli, len(v), bes, sum(h for _, h in v)))
    ok = same == 1000 and moved_dead == on_dead and moved_other == 0 and len(dist) == 3 and min(dist.values()) > 250
    ok = ok and all(len({b for b, _ in v}) == 1 for v in groups.values())
    print("LB_CHECKS_OK" if ok else "LB_CHECKS_FAILED")
    return ok

if __name__ == "__main__":
    if len(sys.argv) == 3 and sys.argv[1] == "--analyze":
        sys.exit(0 if analyze(sys.argv[2]) else 1)
    write(scenario())
