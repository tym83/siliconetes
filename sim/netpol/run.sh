#!/bin/sh
# Build and run the netpol_card testbench with Verilator from any cwd. OBJ overrides the build directory.
set -e
cd "$(dirname "$0")"
OBJ=${OBJ:-obj_dir}
verilator --binary --timing -Wno-fatal --top-module tb_netpol_card -Mdir "$OBJ" \
  ../../rtl/netpol/netpol_card.sv tb_netpol_card.sv >"$OBJ.build.log" 2>&1 || { cat "$OBJ.build.log"; exit 1; }
"$OBJ/Vtb_netpol_card"
