#!/bin/sh
# Build and run the kv_probe testbench with Verilator from any cwd. OBJ overrides the build directory.
set -e
cd "$(dirname "$0")"
OBJ=${OBJ:-obj_dir}
verilator --binary --timing -Wno-fatal --top-module tb_kv_probe -Mdir "$OBJ" \
  ../../../rtl/kvcard/kv_probe.sv tb_kv_probe.sv >"$OBJ.build.log" 2>&1 || { cat "$OBJ.build.log"; exit 1; }
"$OBJ/Vtb_kv_probe"
