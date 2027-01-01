#!/bin/sh
# Build and run the netcard testbench with Verilator from any directory.
# OBJ_DIR overrides the build directory (default: outside the repository).
set -e
HERE=$(cd "$(dirname "$0")" && pwd)
ROOT=$(cd "$HERE/../.." && pwd)
OBJ=${OBJ_DIR:-${TMPDIR:-/tmp}/rtla2-obj/netcard}
mkdir -p "$OBJ"
verilator --binary --timing -Wno-fatal -Wno-lint -Wno-style --top-module tb_netcard -Mdir "$OBJ" -o Vtb \
  "$ROOT/rtl/netcard/netcard.sv" "$ROOT/rtl/netcard/netcard_lb.sv" "$ROOT/rtl/netcard/netcard_policy.sv" "$HERE/tb_netcard.sv" >"$OBJ/build.log" 2>&1 || { cat "$OBJ/build.log"; exit 1; }
cd "$HERE" && "$OBJ/Vtb"
