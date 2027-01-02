#!/bin/sh
# RTL-to-GDS for one block with LibreLane (Classic flow, sky130A, sky130_fd_sc_hd):
#   eda/layout.sh <block> <clock_period_ns> [core_utilization_pct]
# Runs in /work/runs/<block>; copies metrics and signoff reports to logs/eda/layout/<block>/,
# the GDS (gzipped) to eda/gds/ and renders PNGs to docs/img/eda/.
set -e
ROOT=$(cd "$(dirname "$0")/.." && pwd)
. "$ROOT/eda/blocks.sh"
b=$1; PERIOD=$2; UTIL=${3:-40}
block_info "$b"
b=$BN
# LibreLane's synthesis always runs the Yosys fsm pass; for the blocks where that pass never
# finishes (SYNTH_OPTS=-nofsm, see blocks.sh) the flow starts from the equivalent generic netlist
# of eda/synth.sh, which eda/gls.sh has checked against the RTL trace.
[ -n "$SYNTH_OPTS" ] && FILES=$ROOT/eda/netlists/$b.generic.v
PDK_ROOT=${PDK_ROOT:-/work/pdk}
RUN=/work/runs/$b; LOG=$ROOT/logs/eda/layout/$b; mkdir -p "$RUN" "$LOG" "$ROOT/eda/gds" "$ROOT/docs/img/eda"
{
  echo "DESIGN_NAME: $TOP"
  echo "VERILOG_FILES:"; for f in $FILES; do echo "  - $f"; done
  echo "CLOCK_PORT: clk"
  echo "CLOCK_PERIOD: $PERIOD"
  echo "FP_CORE_UTIL: $UTIL"
  echo "PL_TARGET_DENSITY_PCT: $((UTIL + 15))"
  echo "RUN_LINTER: false"
} > "$RUN/config.yaml"
cp "$RUN/config.yaml" "$LOG/config.yaml"
cd "$RUN"
[ -n "$POST_ONLY" ] || librelane --pdk-root "$PDK_ROOT" --run-tag r1 --overwrite config.yaml > "$LOG/flow.log" 2>&1 || true
F=$RUN/runs/r1/final
# LibreLane exits non-zero on deferred errors (for example setup violations in the slow corner)
# after writing all final views; only a run without final/metrics.json is a failure.
[ -f "$F/metrics.json" ] || { tail -40 "$LOG/flow.log"; exit 1; }
grep -a -A12 "deferred errors" "$LOG/flow.log" | cut -c21-80 > "$LOG/deferred-errors.txt" || true
cp "$F/metrics.json" "$LOG/metrics.json"
for r in $(ls -d "$RUN"/runs/r1/*-magic-drc "$RUN"/runs/r1/*-netgen-lvs "$RUN"/runs/r1/*-klayout-drc "$RUN"/runs/r1/*-checker-* 2>/dev/null); do
  for f in "$r"/*.rpt "$r"/*.log "$r"/*.json; do [ -f "$f" ] && cp "$f" "$LOG/$(basename "$r")__$(basename "$f")"; done
done
gzip -c "$F/gds/$TOP.gds" > "$ROOT/eda/gds/$b.gds.gz"
klayout -b -r "$ROOT/eda/render.py" -rd gds="$F/gds/$TOP.gds" -rd out="$ROOT/docs/img/eda/$b" \
  -rd lyp="$PDK_ROOT/sky130A/libs.tech/klayout/tech/sky130A.lyp" > "$LOG/render.log" 2>&1
python3 "$ROOT/eda/metrics.py" "$LOG/metrics.json" | tee "$LOG/summary.txt"
