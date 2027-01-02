#!/usr/bin/env python3
"""Write xnor_eq8.sp: an 8-bit resourceVersion equality comparator (static CMOS XNOR per bit,
NAND4 + NOR2 tree) driven by a sequence of compares against a stored value B."""
B = 0xA5
SEQ = [0xA5, 0xA4, 0xA5, 0x25, 0xA5, 0x5A, 0xA5, 0xA5]   # a new compare every PERIOD
PERIOD, TR, VDD = 2.0, 0.05, 1.8                        # ns, ns, V

def pwl(bits):
    pts, prev = [(0.0, bits[0])], bits[0]
    for k, v in enumerate(bits[1:], 1):
        t = k * PERIOD
        pts += [(t, prev), (t + TR, v)]
        prev = v
    return " ".join(f"{t:.3f}n {VDD if v else 0}" for t, v in pts)

lines = ["* 8-bit equality comparator for resourceVersion (optimistic concurrency check), sky130 tt 27 C.",
         "* Per bit: static CMOS XNOR (8T) with input inverters; tree: 2x NAND4 + NOR2. output match loaded with 5 fF (node is not called eq: that is an ngspice operator).",
         f"* Stored value B = 0x{B:02X}; A sequence (one compare every {PERIOD} ns): " + " ".join(f"{a:02X}" for a in SEQ),
         ".include sky130_lib.spice",
         ".param l=0.15 wn=0.42 wp=0.84",
         ".subckt inv a y vdd vss",
         "XP y a vdd vdd sky130_fd_pr__pfet_01v8 w={wp} l={l}",
         "XN y a vss vss sky130_fd_pr__nfet_01v8 w={wn} l={l}",
         ".ends",
         "* y = a XNOR b = ab + a'b'",
         ".subckt xnor2 a b y vdd vss",
         "Xia a an vdd vss inv", "Xib b bn vdd vss inv",
         "XP1 y  an p1 vdd sky130_fd_pr__pfet_01v8 w={wp} l={l}",
         "XP2 p1 bn vdd vdd sky130_fd_pr__pfet_01v8 w={wp} l={l}",
         "XP3 y  a  p2 vdd sky130_fd_pr__pfet_01v8 w={wp} l={l}",
         "XP4 p2 b  vdd vdd sky130_fd_pr__pfet_01v8 w={wp} l={l}",
         "XN1 y  a  n1 vss sky130_fd_pr__nfet_01v8 w={wn} l={l}",
         "XN2 n1 bn vss vss sky130_fd_pr__nfet_01v8 w={wn} l={l}",
         "XN3 y  an n2 vss sky130_fd_pr__nfet_01v8 w={wn} l={l}",
         "XN4 n2 b  vss vss sky130_fd_pr__nfet_01v8 w={wn} l={l}",
         ".ends",
         ".subckt nand4 a b c d y vdd vss"]
for i, g in enumerate("abcd"):
    lines.append(f"XP{i} y {g} vdd vdd sky130_fd_pr__pfet_01v8 w={{wp}} l={{l}}")
lines += ["XN0 y a m1 vss sky130_fd_pr__nfet_01v8 w={4*wn} l={l}",
          "XN1 m1 b m2 vss sky130_fd_pr__nfet_01v8 w={4*wn} l={l}",
          "XN2 m2 c m3 vss sky130_fd_pr__nfet_01v8 w={4*wn} l={l}",
          "XN3 m3 d vss vss sky130_fd_pr__nfet_01v8 w={4*wn} l={l}",
          ".ends",
          ".subckt nor2 a b y vdd vss",
          "XP0 y a m1 vdd sky130_fd_pr__pfet_01v8 w={2*wp} l={l}",
          "XP1 m1 b vdd vdd sky130_fd_pr__pfet_01v8 w={2*wp} l={l}",
          "XN0 y a vss vss sky130_fd_pr__nfet_01v8 w={wn} l={l}",
          "XN1 y b vss vss sky130_fd_pr__nfet_01v8 w={wn} l={l}",
          ".ends",
          f"Vdd vdd 0 {VDD}"]
for i in range(8):
    lines.append(f"Va{i} ina{i} 0 PWL({pwl([(a >> i) & 1 for a in SEQ])})")
    lines.append(f"Vb{i} b{i} 0 {VDD if (B >> i) & 1 else 0}")
    lines.append(f"Xx{i} ina{i} b{i} xo{i} vdd 0 xnor2")
lines += ["Xn0 xo0 xo1 xo2 xo3 hn0 vdd 0 nand4", "Xn1 xo4 xo5 xo6 xo7 hn1 vdd 0 nand4",
          "Xnr hn0 hn1 match vdd 0 nor2", "Cm match 0 5f",
          f".tran 1p {len(SEQ) * PERIOD}n", ".control", "run"]
# delays: compare k starts at k*PERIOD; input 50 % is at k*PERIOD + TR/2
for k in range(1, len(SEQ)):
    t0 = k * PERIOD + TR / 2
    prev = SEQ[k - 1] == B
    cur = SEQ[k] == B
    if prev != cur:
        edge = "rise" if cur else "fall"
        lines.append(f"meas tran t_eq_{edge}_{k} when v(match)=0.9 {edge}=LAST from={t0:.3f}n to={(k + 1) * PERIOD:.3f}n")
        lines.append(f"let d_eq_{edge}_{k} = t_eq_{edge}_{k} - {t0:.3f}e-9")
        lines.append(f"print d_eq_{edge}_{k}")
    lines.append(f"meas tran q_{k} integ i(Vdd) from={k * PERIOD:.3f}n to={(k + 1) * PERIOD:.3f}n")
    lines.append(f"let e_{k} = -q_{k} * {VDD}")
    lines.append(f"print e_{k}")
lines += ["wrdata xnor_eq8.dat v(ina0) v(ina7) v(xo0) v(hn0) v(match)", ".endc", ".end"]
open("xnor_eq8.sp", "w").write("\n".join(lines) + "\n")
