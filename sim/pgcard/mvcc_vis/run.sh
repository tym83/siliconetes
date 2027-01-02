#!/bin/sh
# Build and run the mvcc_vis testbench with Verilator from any cwd. OBJ overrides the build directory.
set -e
cd "$(dirname "$0")"
OBJ=${OBJ:-obj_dir}
verilator --binary --timing -Wno-fatal --top-module tb_mvcc_vis -Mdir "$OBJ" \
  ../../../rtl/pgcard/mvcc_vis.sv tb_mvcc_vis.sv >"$OBJ.build.log" 2>&1 || { cat "$OBJ.build.log"; exit 1; }
"$OBJ/Vtb_mvcc_vis"
