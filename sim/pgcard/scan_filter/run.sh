#!/bin/sh
# Build and run the scan_filter testbench with Verilator from any cwd. OBJ overrides the build directory.
set -e
cd "$(dirname "$0")"
OBJ=${OBJ:-obj_dir}
verilator --binary --timing -Wno-fatal --top-module tb_scan_filter -Mdir "$OBJ" \
  ../../../rtl/pgcard/mvcc_vis.sv ../../../rtl/pgcard/scan_filter.sv tb_scan_filter.sv \
  >"$OBJ.build.log" 2>&1 || { cat "$OBJ.build.log"; exit 1; }
"$OBJ/Vtb_scan_filter"
