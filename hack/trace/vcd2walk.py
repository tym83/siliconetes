#!/usr/bin/env python3
"""Turn a VCD trace of one object store engine command into a readable signal walk:
state transitions, every memory transaction with its region, the response and the watch event.
Usage: vcd2walk.py trace.vcd [rtl/ose/ose_top.sv]"""
import re
import sys

vcd = sys.argv[1]
sv = sys.argv[2] if len(sys.argv) > 2 else "rtl/ose/ose_top.sv"
src = open(sv).read()
enum = re.search(r"typedef enum logic \[\d+:0\] \{(.*?)\} state_t;", src, re.S).group(1)
states = [s.strip() for s in re.sub(r"//.*", "", enum).replace("\n", " ").split(",") if s.strip()]
ops = {0: "NOP", 1: "GET", 2: "CREATE", 3: "UPDATE", 4: "DELETE", 5: "SCAN", 6: "HIST", 7: "SUB", 8: "COMPACT", 9: "REPLAY"}
status = {0: "OK", 1: "NOTFOUND", 2: "EXISTS", 3: "MISMATCH", 4: "FULL", 5: "RINGFULL", 6: "BADCMD", 7: "COMPACTED"}

want = {"clk", "st", "mem_req", "mem_we", "mem_addr", "mem_ack", "mem_wdata", "mem_rdata", "cmd_valid", "cmd_ready",
        "cmd_op", "resp_valid", "resp_status", "resp_rev", "ev_valid", "ev_rev", "base_ht", "base_dir", "base_keys",
        "base_slot", "base_ring", "base_subs", "base_cmdk", "base_sfree", "base_dfree", "ht_mask", "max_dir",
        "max_slot", "ring_mask", "cur_rev"}
ids, val, scope = {}, {}, []
lines = open(vcd).read().split("\n")
i = 0
while i < len(lines):
    t = lines[i].split()
    i += 1
    if not t:
        continue
    if t[0] == "$scope":
        scope.append(t[2])
    elif t[0] == "$upscope":
        scope.pop()
    elif t[0] == "$var":
        name = t[4]
        # prefer the signals inside the ose_top scope over the TOP-level copies
        if name in want and (name not in ids.values() or (scope and scope[-1] == "ose_top")):
            for k in [k for k, v in ids.items() if v == name]:
                del ids[k]
            ids[t[3]] = name
    elif t[0] == "$enddefinitions":
        break

def region(a):
    b = {k: val.get(k, 0) for k in want}
    regs = [("CMDK", b["base_cmdk"], 1), ("SUBS", b["base_subs"], 1), ("HT", b["base_ht"], 1),
            ("DIR", b["base_dir"], 2), ("DFREE", b["base_dfree"], 1), ("SFREE", b["base_sfree"], 1),
            ("KEYS", b["base_keys"], 64), ("SLOT", b["base_slot"], 8), ("RING", b["base_ring"], 1)]
    regs.sort(key=lambda r: r[1])
    best = None
    for n, base, stride in regs:
        if a >= base:
            best = (n, base, stride)
    if not best:
        return "?"
    n, base, stride = best
    off = a - base
    return f"{n}[{off // stride}]" + (f".w{off % stride}" if stride > 1 else "")

cycle, prev_clk, prev_st, clk_rose = 0, 0, None, False
out, reads, writes, sram, dram = [], 0, 0, 0, 0
prev_bus = {}
t0 = None
def sample():
    global prev_st, reads, writes, t0
    st = val.get("st")
    if st is not None and st != prev_st:
        name = states[st] if st < len(states) else str(st)
        out.append(f"{cycle:6d}  state  {name}")
        prev_st = st
    if val.get("cmd_valid") and val.get("cmd_ready"):
        t0 = cycle
        out.append(f"{cycle:6d}  cmd    {ops.get(val.get('cmd_op', 0), '?')} accepted")
    # the harness raises mem_ack before the edge on which the engine takes the data, so the
    # transaction belongs to the request that was on the bus at the previous sample
    if val.get("mem_ack") and prev_bus.get("mem_req"):
        a = prev_bus.get("mem_addr", 0)
        if prev_bus.get("mem_we"):
            writes += 1
            out.append(f"{cycle:6d}  mem    write {region(a):16s} <- 0x{prev_bus.get('mem_wdata', 0):016x}")
        else:
            reads += 1
            out.append(f"{cycle:6d}  mem    read  {region(a):16s} -> 0x{val.get('mem_rdata', 0):016x}")
    if val.get("resp_valid"):
        out.append(f"{cycle:6d}  resp   status {status.get(val.get('resp_status', 0), '?')} rev {val.get('resp_rev', 0)}")
    if val.get("ev_valid"):
        out.append(f"{cycle:6d}  event  watch event for rev {val.get('ev_rev', 0)} to the fan-out")
    prev_bus.clear()
    prev_bus.update({k: val.get(k, 0) for k in ("mem_req", "mem_we", "mem_addr", "mem_wdata")})

for line in lines[i:]:
    if not line:
        continue
    c = line[0]
    if c == "#":
        # values at the end of the timestamp in which the clock rose: the state after that edge
        if clk_rose:
            cycle += 1
            sample()
            clk_rose = False
        continue
    if c == "b":
        v, k = line[1:].split()
        if k in ids:
            try:
                val[ids[k]] = int(v, 2)
            except ValueError:
                val[ids[k]] = 0
    elif c in "01xz":
        k = line[1:]
        if k in ids:
            name = ids[k]
            nv = 1 if c == "1" else 0
            if name == "clk":
                if nv == 1 and prev_clk == 0:
                    clk_rose = True
                prev_clk = nv
            val[name] = nv

print("\n".join(out))
print(f"\n{cycle} cycles traced; {reads} memory reads, {writes} memory writes")
