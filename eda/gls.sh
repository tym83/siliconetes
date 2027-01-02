#!/bin/sh
# Gate-level simulation of one block: eda/gls.sh <block>
# Runs sim/<block>/tb_<top>.sv three times in scratch copies under $GLS_DIR (default /work/gls/<block>):
#   rtl/    RTL with Verilator --binary --timing (the reference, as in sim/<block>/run.sh)
#   gate/   Yosys generic netlist (eda/netlists/<block>.generic.v) + Yosys simcells.v with Icarus Verilog
#   gatev/  the same netlist with Verilator (separates netlist bugs from simulator scheduling races)
# and compares the trace.out files with the RTL one. Needs eda/synth.sh <block> first.
# Testbench variants: TB_DEFINE=<macro> compiles the testbench with that define and TRACE=<file>
# names the trace it writes; with NAME=<unit>-<variant> the results get their own log names, while
# NETLIST=<unit> keeps using the unit's netlist (example: ose with RING_TEST, see README).
set -e
ROOT=$(cd "$(dirname "$0")/.." && pwd)
. "$ROOT/eda/blocks.sh"
b=$1; block_info "$b"; b=$BN
SIMCELLS=${SIMCELLS:-/work/share/simcells.v}
TB=$SIMDIR/tb_$TOP.sv
[ -f "$TB" ] || { echo "$b: no testbench $TB"; exit 2; }
D=${GLS_DIR:-/work/gls}/$b; LOG=$ROOT/logs/eda/gls; mkdir -p "$LOG"
NET=$ROOT/eda/netlists/${NETLIST:-$b}.generic.v
TRACE=${TRACE:-trace.out}
VDEF=""; IDEF=""; [ -n "$TB_DEFINE" ] && VDEF="+define+$TB_DEFINE" && IDEF="-D$TB_DEFINE"
VFLAGS="--binary --timing -Wno-fatal -Wno-lint -Wno-style $VDEF --top-module tb_$TOP -Mdir obj"
for k in rtl gate gatev; do mkdir -p "$D/$k"; cp -r "$SIMDIR/." "$D/$k/"; : > "$D/$k/$TRACE"; done
# The netlist has no parameters. If the testbench passes #(...) to the DUT, the gate runs use a copy
# without it; the overrides must equal the RTL defaults (the ASIC tile), which the copy records.
GTB=$D/tb_gate.sv
python3 - "$TB" "$TOP" "$GTB" > "$LOG/$b.tb_gate.txt" <<'PY'
import re, sys
src, top, dst = sys.argv[1:]
t = open(src).read()
pat = re.compile(r"(\b%s)\s*#\s*\(((?:[^()]|\([^()]*\))*)\)" % re.escape(top))
m = pat.search(t)
if m:
    print("// gate-level copy: removed DUT parameter overrides #(%s)" % m.group(2).strip())
    t = pat.sub(r"\1", t, count=1)
open(dst, "w").write(t)
PY
( cd "$D/rtl" && verilator $VFLAGS $FILES $TBDEPS "$TB" > build.log 2>&1 && ./obj/Vtb_$TOP ) > "$LOG/$b.rtl.log" 2>&1 || true
( cd "$D/gate" && iverilog -g2012 $IDEF -o tb.vvp -s tb_$TOP "$GTB" "$NET" $TBDEPS "$SIMCELLS" \
    && vvp -n tb.vvp ) > "$LOG/$b.gate.log" 2>&1 || true
( cd "$D/gatev" && verilator $VFLAGS "$GTB" "$NET" $TBDEPS "$SIMCELLS" > build.log 2>&1 && ./obj/Vtb_$TOP ) \
    > "$LOG/$b.gatev.log" 2>&1 || true
for k in rtl gate gatev; do cp "$D/$k/$TRACE" "$LOG/$b.$k.trace"; done
same() { if [ -s "$LOG/$b.rtl.trace" ] && cmp -s "$LOG/$b.rtl.trace" "$LOG/$b.$1.trace"; then echo identical; else echo DIFFERENT; fi; }
pass() { grep -c "^PASS" "$LOG/$b.$1.log" || true; }
echo "$b rtl_pass=$(pass rtl) icarus_gate_pass=$(pass gate) verilator_gate_pass=$(pass gatev)" \
  "trace_lines=$(wc -l < "$LOG/$b.rtl.trace") icarus_gate_vs_rtl=$(same gate) verilator_gate_vs_rtl=$(same gatev)" \
  | tee "$LOG/$b.summary"
