#!/usr/bin/env python3
"""Reference model of rtl/sched/sched_core.sv and generator of vectors.txt.

vectors.txt, one transaction per line, 11 hex fields:
  0 idx cpu_free mem_free gpu_free cpu_recip mem_recip labels taints ready unsched   node write
  1 cpu mem gpu labels tols assume exp_none exp_node exp_score 0                     pod request
Run with --check trace.out to compare an RTL trace with the model line by line.
"""
import os, random, sys

N = 16
ALLOC_CPU = [2000, 4000, 8000, 16000, 32000, 64000]
ALLOC_MEM = [4096, 8192, 16384, 65536, 131072, 262144]

def recip(alloc):
    return (100 << 16) // alloc

def score(node, pod):
    def s(free, req, rc):
        return min(100, ((free - req) * rc) >> 16)
    return (s(node["cpu"], pod["cpu"], node["crc"]) + s(node["mem"], pod["mem"], node["mrc"])) >> 1

def feasible(node, pod):
    return (node["cpu"] >= pod["cpu"] and node["mem"] >= pod["mem"] and node["gpu"] >= pod["gpu"]
            and node["lab"] & pod["lab"] == pod["lab"] and node["tnt"] & ~pod["tol"] & 0xFFFF == 0
            and node["rdy"] and not node["uns"])

def schedule(table, pod):
    best = None
    for i, n in enumerate(table):
        if feasible(n, pod):
            sc = score(n, pod)
            if best is None or sc > best[1]:      # strict: lowest index wins ties
                best = (i, sc)
    if best and pod["assume"]:
        n = table[best[0]]
        n["cpu"] -= pod["cpu"]; n["mem"] -= pod["mem"]; n["gpu"] -= pod["gpu"]
    return best

def rand_node(rnd):
    ac, am = rnd.choice(ALLOC_CPU), rnd.choice(ALLOC_MEM)
    return dict(cpu=rnd.randint(0, ac), mem=rnd.randint(0, am), gpu=rnd.choice([0, 0, 0, 1, 2, 4, 8]),
                crc=recip(ac), mrc=recip(am), lab=rnd.getrandbits(6) | (1 << 31),
                tnt=rnd.choice([0, 0, 0, 0, 1, 2, 3]), rdy=int(rnd.random() < 0.9), uns=int(rnd.random() < 0.1))

def rand_pod(rnd):
    return dict(cpu=rnd.choice([0, 100, 250, 500, 1000, 2000, 4000, 8000, 16000]),
                mem=rnd.choice([0, 128, 512, 1024, 4096, 16384, 65536]),
                gpu=rnd.choice([0, 0, 0, 0, 1, 2, 4]),
                lab=rnd.choice([0, 0, 1, 2, 4, 3, 1 << 31]), tol=rnd.choice([0, 0, 1, 2, 3, 0xFFFF]),
                assume=int(rnd.random() < 0.5))

def main():
    rnd = random.Random(1701)
    table, lines, stats = [None] * N, [], dict(found=0, none=0, assume=0, single_updates=0, reloads=0)
    def write(i, n):
        table[i] = dict(n)
        lines.append((0, i, n["cpu"], n["mem"], n["gpu"], n["crc"], n["mrc"], n["lab"], n["tnt"], n["rdy"], n["uns"]))
    for case in range(1200):
        c = rnd.random()
        if case == 0 or c < 0.08:
            stats["reloads"] += 1
            if rnd.random() < 0.3:                           # identical nodes: tie-break by index
                n = rand_node(rnd); n.update(rdy=1, uns=0, tnt=0)
                for i in range(N):
                    write(i, n)
            else:
                for i in range(N):
                    write(i, rand_node(rnd))
        elif c < 0.4:                                        # single-entry update, e.g. GPU hot-plug
            stats["single_updates"] += 1
            i = rnd.randrange(N); n = dict(table[i])
            k = rnd.random()
            if k < 0.5:
                n["gpu"] = rnd.choice([0, 1, 2, 4, 8])
            elif k < 0.75:
                n["rdy"] ^= 1
            else:
                n["uns"] ^= 1
            write(i, n)
        pod = rand_pod(rnd)
        best = schedule(table, pod)
        stats["found" if best else "none"] += 1
        stats["assume"] += pod["assume"] and best is not None
        lines.append((1, pod["cpu"], pod["mem"], pod["gpu"], pod["lab"], pod["tol"], pod["assume"],
                      int(best is None), best[0] if best else 0, best[1] if best else 0, 0))
    here = os.path.dirname(os.path.abspath(__file__))
    with open(os.path.join(here, "vectors.txt"), "w") as f:
        for l in lines:
            f.write(" ".join("%x" % v for v in l) + "\n")
    print("pods=%d %s" % (sum(l[0] == 1 for l in lines), stats))

def check(trace):
    """Compare trace.out (cycle none node score cycles) with the expectations in vectors.txt."""
    here = os.path.dirname(os.path.abspath(__file__))
    exp = [l.split() for l in open(os.path.join(here, "vectors.txt")) if l.startswith("1 ")]
    got = [l.split() for l in open(trace)]
    bad = 0
    for i, (e, g) in enumerate(zip(exp, got)):
        en, ei, es = int(e[7], 16), int(e[8], 16), int(e[9], 16)
        gn, gi, gs = int(g[1], 16), int(g[2], 16), int(g[3], 16)
        if (en, (0 if en else ei), (0 if en else es)) != (gn, (0 if gn else gi), (0 if gn else gs)):
            bad += 1
            print("case %d: model none=%d node=%d score=%d, rtl none=%d node=%d score=%d" % (i, en, ei, es, gn, gi, gs))
    cyc = sorted(set(int(g[4], 16) for g in got))
    none = sum(int(g[1], 16) for g in got)
    print("model_vs_rtl cases=%d agree=%d disagree=%d rtl_placed=%d rtl_none=%d rtl_cycles=%s"
          % (len(exp), len(exp) - bad, bad, len(got) - none, none, cyc))
    print("AGREE" if bad == 0 and len(exp) == len(got) and len(exp) >= 1000 else "DISAGREE")
    return bad == 0

if __name__ == "__main__":
    if len(sys.argv) == 3 and sys.argv[1] == "--check":
        sys.exit(0 if check(sys.argv[2]) else 1)
    main()
