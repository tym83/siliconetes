#!/bin/sh
# Build and run the expansion-bus testbench (xbus + two gpu_card models) with Verilator.
# OBJ overrides the build directory.
set -e
cd "$(dirname "$0")"
OBJ=${OBJ:-obj_dir}
verilator --binary --timing -Wno-fatal -Wno-lint -Wno-style --top-module tb_xbus -Mdir "$OBJ" \
  ../../rtl/xbus/xbus_ltssm.sv ../../rtl/xbus/devdisc.sv ../../rtl/xbus/xbus.sv \
  ../../rtl/gpu/gpu_card.sv tb_xbus.sv >"$OBJ.build.log" 2>&1 || { cat "$OBJ.build.log"; exit 1; }
"$OBJ/Vtb_xbus"
