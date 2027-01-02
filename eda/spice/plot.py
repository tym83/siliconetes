#!/usr/bin/env python3
"""Plot the ngspice results and compute the static noise margin from the butterfly curves.
Usage: plot.py <dat dir> <png dir>"""
import sys
import numpy as np
import matplotlib
matplotlib.use("Agg")
import matplotlib.pyplot as plt

dat, img = sys.argv[1], sys.argv[2]

def load(name):
    # wrdata writes x y pairs per vector: t v1 t v2 ...
    a = np.loadtxt(f"{dat}/{name}")
    return a[:, 0], a[:, 1::2]

def snm(x, f):
    """Seevinck: rotate the butterfly by 45 degrees, the largest square in a lobe has a diagonal equal
    to the largest vertical gap between the two rotated curves; side = gap / sqrt(2)."""
    s = np.sqrt(2)
    ua, va = (x - f) / s, (x + f) / s          # curve y = f(x)
    ub, vb = (f - x) / s, (f + x) / s          # mirrored curve x = f(y)
    o = np.argsort(ub)
    u = np.linspace(max(ua.min(), ub.min()), min(ua.max(), ub.max()), 4000)
    d = np.interp(u, ua, va) - np.interp(u, ub[o], vb[o])
    return min(d.max(), -d.min()) / s

t, v = load("sram6t.dat")
fig, ax = plt.subplots(3, 1, figsize=(10, 7), sharex=True)
ax[0].plot(t * 1e9, v[:, 0], label="WL"); ax[0].set_ylabel("V"); ax[0].legend(loc="upper right")
ax[1].plot(t * 1e9, v[:, 1], label="BL"); ax[1].plot(t * 1e9, v[:, 2], label="BLB")
ax[1].set_ylabel("V"); ax[1].legend(loc="lower right")
ax[2].plot(t * 1e9, v[:, 3], label="Q"); ax[2].plot(t * 1e9, v[:, 4], label="QB")
ax[2].set_ylabel("V"); ax[2].set_xlabel("time, ns"); ax[2].legend(loc="upper right")
ax[0].set_title("sky130 6T SRAM cell: write 1, read, write 0, read, hold (tt, 1.8 V, 50 fF bitlines)")
fig.tight_layout(); fig.savefig(f"{img}/sram6t_transient.png", dpi=130)

x, v = load("sram_snm.dat")
fig, ax = plt.subplots(figsize=(6, 6))
res = {}
for col, mode in [(0, "read"), (1, "hold")]:
    f = v[:, col]
    res[mode] = snm(x, f)
    l, = ax.plot(x, f, label=f"{mode}: SNM = {res[mode] * 1000:.0f} mV")
    ax.plot(f, x, color=l.get_color())
ax.set_xlabel("V(Q), V"); ax.set_ylabel("V(QB), V"); ax.set_aspect("equal"); ax.legend()
ax.set_title("6T cell butterfly curves (sky130 tt)")
fig.tight_layout(); fig.savefig(f"{img}/sram6t_butterfly.png", dpi=130)
print(f"read_snm_mV={res['read'] * 1000:.1f} hold_snm_mV={res['hold'] * 1000:.1f}")

t, v = load("xnor_eq8.dat")
fig, ax = plt.subplots(3, 1, figsize=(10, 6), sharex=True)
ax[0].plot(t * 1e9, v[:, 0], label="A[0]"); ax[0].plot(t * 1e9, v[:, 1], label="A[7]"); ax[0].legend(loc="upper right")
ax[1].plot(t * 1e9, v[:, 2], label="XNOR bit 0"); ax[1].plot(t * 1e9, v[:, 3], label="NAND4 (bits 0-3)"); ax[1].legend(loc="upper right")
ax[2].plot(t * 1e9, v[:, 4], label="match (A == B)"); ax[2].legend(loc="upper right"); ax[2].set_xlabel("time, ns")
ax[0].set_title("8-bit resourceVersion equality comparator, B = 0xA5 (sky130 tt, 1.8 V)")
fig.tight_layout(); fig.savefig(f"{img}/xnor_eq8_transient.png", dpi=130)

t, v = load("stdcell.dat")
fig, ax = plt.subplots(2, 1, figsize=(10, 5), sharex=True)
ax[0].plot(t * 1e9, v[:, 0], label="nand2_1 input A"); ax[0].plot(t * 1e9, v[:, 1], label="nand2_1 output Y (FO4)")
ax[0].legend(loc="upper right")
ax[1].plot(t * 1e9, v[:, 2], label="CLK"); ax[1].plot(t * 1e9, v[:, 3], label="D"); ax[1].plot(t * 1e9, v[:, 4], label="Q (FO4)")
ax[1].legend(loc="upper right"); ax[1].set_xlabel("time, ns")
ax[0].set_title("sky130_fd_sc_hd__nand2_1 and __dfxtp_1 from their transistor netlists (tt, 1.8 V)")
fig.tight_layout(); fig.savefig(f"{img}/stdcell_nand2_dfxtp.png", dpi=130)
