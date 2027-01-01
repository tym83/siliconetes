#!/bin/sh
# Build and run the reconciler testbench with Verilator from any directory.
# OBJ_DIR overrides the build directory (default: outside the repository).
set -e
HERE=$(cd "$(dirname "$0")" && pwd)
ROOT=$(cd "$HERE/../.." && pwd)
OBJ=${OBJ_DIR:-${TMPDIR:-/tmp}/rtla2-obj/recon}
mkdir -p "$OBJ"
verilator --binary --timing -Wno-fatal -Wno-lint -Wno-style --top-module tb_reconciler -Mdir "$OBJ" -o Vtb \
  "$ROOT/rtl/recon/reconciler.sv" "$HERE/tb_reconciler.sv" >"$OBJ/build.log" 2>&1 || { cat "$OBJ/build.log"; exit 1; }
cd "$HERE" && "$OBJ/Vtb"
