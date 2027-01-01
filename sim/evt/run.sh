#!/bin/sh
# Build and run the event fabric testbench with Verilator. OBJ overrides the build directory.
set -e
cd "$(dirname "$0")"
OBJ=${OBJ:-obj_dir}
verilator --binary --timing -Wno-fatal -Wno-lint -Wno-style --top-module tb_evt_fabric -Mdir "$OBJ" \
  ../../rtl/evt/evt_fabric.sv tb_evt_fabric.sv >"$OBJ.build.log" 2>&1 || { cat "$OBJ.build.log"; exit 1; }
"$OBJ/Vtb_evt_fabric"
