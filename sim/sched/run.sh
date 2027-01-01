#!/bin/sh
# Build and run the sched_core testbench with Verilator from any directory.
# OBJ_DIR overrides the build directory (default: outside the repository).
set -e
HERE=$(cd "$(dirname "$0")" && pwd)
ROOT=$(cd "$HERE/../.." && pwd)
OBJ=${OBJ_DIR:-${TMPDIR:-/tmp}/rtla2-obj/sched}
mkdir -p "$OBJ"
verilator --binary --timing -Wno-fatal -Wno-lint -Wno-style --top-module tb_sched_core -Mdir "$OBJ" -o Vtb \
  "$ROOT/rtl/sched/sched_core.sv" "$HERE/tb_sched_core.sv" >"$OBJ/build.log" 2>&1 || { cat "$OBJ/build.log"; exit 1; }
cd "$HERE" && "$OBJ/Vtb"
