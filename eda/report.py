#!/usr/bin/env python3
"""Build the results tables of eda/README.md from the summaries under logs/eda/.
Usage: eda/report.py > tables.md, then paste between the results markers of eda/README.md."""
import glob, json, os, re

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
L = "../logs/eda"   # links are relative to eda/

def kv(path):
    if not os.path.exists(path):
        return {}
    txt = open(path).read().split()
    return dict(t.split("=", 1) for t in txt if "=" in t)

def link(text, rel):
    return f"[{text}]({L}/{rel})" if os.path.exists(f"{ROOT}/logs/eda/{rel}") else "n/a"

def names(sub, ext):
    return {os.path.basename(p)[:-len(ext)] for p in glob.glob(f"{ROOT}/logs/eda/{sub}/*{ext}")}
# units and variants: everything that has a synthesis or a gate-level summary
blocks = sorted(names("synth", ".summary") | names("gls", ".summary"))
print("### Gate level (Yosys) and gate-level simulation\n")
print("| unit | top | generic cells | sky130 cells | flip-flops | sky130 area, µm² | est. fmax, MHz | "
      "GLS Icarus vs RTL | GLS Verilator vs RTL | trace lines |")
print("|---|---|---:|---:|---:|---:|---:|---|---|---:|")
for b in blocks:
    s = kv(f"{ROOT}/logs/eda/synth/{b}.summary")
    g = kv(f"{ROOT}/logs/eda/gls/{b}.summary")
    if not s:
        print(f"| {b} | (testbench variant) | | | | | | "
              f"{link(g.get('icarus_gate_vs_rtl', 'n/a'), f'gls/{b}.gate.log')} | "
              f"{link(g.get('verilator_gate_vs_rtl', 'n/a'), f'gls/{b}.gatev.log')} | "
              f"{link(g.get('trace_lines', 'n/a'), f'gls/{b}.rtl.trace')} |")
        continue
    area = f"{float(s['area_um2']):,.0f}"
    print(f"| {b} | `{s['top']}` | {link(s['generic_cells'], f'synth/{b}.generic.stat')} | "
          f"{link(s['sky130_cells'], f'synth/{b}.sky130.stat')} | {s['flops']} | {link(area, f'synth/{b}.sky130.stat')} | "
          f"{link(s['fmax_MHz'], f'synth/{b}.sta.log')} | "
          f"{link(g.get('icarus_gate_vs_rtl', 'n/a'), f'gls/{b}.gate.log')} | "
          f"{link(g.get('verilator_gate_vs_rtl', 'n/a'), f'gls/{b}.gatev.log')} | "
          f"{link(g.get('trace_lines', 'n/a'), f'gls/{b}.rtl.trace')} |")

print("\n### Layout (LibreLane 3.1.1 Classic flow, sky130A, sky130_fd_sc_hd)\n")
print("Power is the LibreLane estimate at the clock target. fmax is 1 / (clock target - setup slack) in the "
      "nominal tt corner (25 °C, 1.80 V) and the nominal ss corner (100 °C, 1.60 V).\n")
print("| block | clock target, ns | die area, mm² | utilization | std cells | power, mW | setup slack tt, ns | "
      "fmax tt, MHz | fmax ss, MHz | hold slack (all corners), ns | Magic DRC | KLayout DRC | LVS errors | antenna violations | render |")
print("|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---|")
for p in sorted(glob.glob(f"{ROOT}/logs/eda/layout/*/metrics.json")):
    b = os.path.basename(os.path.dirname(p))
    m = json.load(open(p))
    cfg = open(f"{ROOT}/logs/eda/layout/{b}/config.yaml").read()
    per = float(re.search(r"CLOCK_PERIOD: ([\d.]+)", cfg).group(1))
    def g(k, d="n/a"):
        return m.get(k, d)
    ws = g("timing__setup__ws__corner:nom_tt_025C_1v80"); wss = g("timing__setup__ws__corner:nom_ss_100C_1v60")
    fmax = "%.1f" % (1000 / (per - ws)); fmax_ss = "%.1f" % (1000 / (per - wss))
    die = g("design__die__area"); pw = g("power__total")
    rel = f"layout/{b}/metrics.json"
    util = "%.2f" % g("design__instance__utilization"); hold = "%.2f" % g("timing__hold__ws")
    print(f"| {b} | {per:g} | {link('%.3f' % (die / 1e6), rel)} | {link(util, rel)} | "
          f"{link(g('design__instance__count__stdcell'), rel)} | {link('%.2f' % (pw * 1000), rel)} | "
          f"{link('%.2f' % ws, rel)} | {fmax} | {fmax_ss} | {link(hold, rel)} | "
          f"{link(g('magic__drc_error__count'), rel)} | {link(g('klayout__drc_error__count'), rel)} | "
          f"{link(g('design__lvs_error__count'), rel)} | {link(g('route__antenna_violation__count'), rel)} | [png](../docs/img/eda/{b}_layout.png) |")

print("\n### FPGA (OSS CAD Suite: Yosys + nextpnr)\n")
print("| block | ECP5 LUT4 | ECP5 FF | ECP5 BRAM / LUTRAM | LFE5U-85F fmax, MHz | iCE40 LUT4 | iCE40 FF | UP5K logic cells | UP5K fmax, MHz |")
print("|---|---:|---:|---:|---:|---:|---:|---:|---:|")
for b in sorted({n.rsplit(".", 1)[0] for n in names("fpga", ".summary")}):
    e = kv(f"{ROOT}/logs/eda/fpga/{b}.ecp5.summary"); i = kv(f"{ROOT}/logs/eda/fpga/{b}.ice40.summary")
    if not e and not i:
        continue
    fi = i.get("fmax_MHz") or ("does not fit" if i else "n/a")
    print(f"| {b} | {link(e.get('block_lut4', 'n/a'), f'fpga/{b}.ecp5.block.stat')} | {e.get('block_ff', 'n/a')} | "
          f"{e.get('block_bram', 'n/a')} / {e.get('block_lutram', 'n/a')} | {link(e.get('fmax_MHz', 'n/a'), f'fpga/{b}.ecp5.pnr.log')} | "
          f"{link(i.get('block_lut4', 'n/a'), f'fpga/{b}.ice40.block.stat')} | {i.get('block_ff', 'n/a')} | "
          f"{i.get('placed_icestorm_lc', 'n/a')} | {link(fi, f'fpga/{b}.ice40.pnr.log')} |")
