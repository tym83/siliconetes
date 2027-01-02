#!/bin/sh
# Regenerate vectors, lint, simulate and synthesize the Valkey card blocks.
# Logs go to logs/kvcard/<block>.{vectors,lint,sim,yosys}.log. Yosys runs a
# generic synthesis (no liberty file) with the default, synthesizable parameters.
set -u
cd "$(dirname "$0")/../.."
export PYTHONDONTWRITEBYTECODE=1
L=logs/kvcard
mkdir -p "$L"
run() {  # run <log> <cmd...>
  log=$1; shift
  { echo "\$ $*"; date -u; nice "$@"; echo "exit=$?"; } >"$log" 2>&1
  tail -3 "$log" | sed "s|^|$(basename "$log"): |"
}
for b in crc16_slot kv_probe; do
  run $L/$b.vectors.log python3 sim/kvcard/$b/gen_vectors.py
  run $L/$b.lint.log verilator --lint-only -Wall --top-module $b rtl/kvcard/$b.sv
  run $L/$b.sim.log sh sim/kvcard/$b/run.sh
  run $L/$b.yosys.log yosys -q -p "read_verilog -sv rtl/kvcard/$b.sv; synth -top $b; tee -o /dev/stdout stat"
done
run $L/sim-all.log sh sim/kvcard/run.sh
