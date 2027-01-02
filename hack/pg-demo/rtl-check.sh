#!/bin/sh
# Regenerate vectors, lint, simulate and synthesize the PostgreSQL card blocks.
# Logs go to logs/pg/<block>.{vectors,lint,sim,yosys}.log.
set -u
cd "$(dirname "$0")/../.."
L=logs/pg
mkdir -p "$L"
run() {  # run <log> <cmd...>
  log=$1; shift
  { echo "\$ $*"; date -u; "$@"; echo "exit=$?"; } >"$log" 2>&1
  tail -3 "$log" | sed "s|^|$(basename "$log"): |"
}
for b in crc32c mvcc_vis scan_filter; do
  case $b in
    scan_filter) srcs="rtl/pgcard/mvcc_vis.sv rtl/pgcard/scan_filter.sv" ;;
    *) srcs="rtl/pgcard/$b.sv" ;;
  esac
  run $L/$b.vectors.log python3 sim/pgcard/$b/gen_vectors.py
  run $L/$b.lint.log verilator --lint-only -Wall --top-module $b $srcs
  run $L/$b.sim.log sim/pgcard/$b/run.sh
  rd=""; for s in $srcs; do rd="$rd read_verilog -sv $s;"; done
  run $L/$b.yosys.log yosys -q -p "$rd synth -top $b; tee -o /dev/stdout stat"
done
