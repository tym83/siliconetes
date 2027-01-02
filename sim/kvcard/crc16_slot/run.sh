#!/bin/sh
# Build and run the crc16_slot testbench with Verilator from any cwd. OBJ overrides the build directory.
set -e
cd "$(dirname "$0")"
OBJ=${OBJ:-obj_dir}
verilator --binary --timing -Wno-fatal --top-module tb_crc16_slot -Mdir "$OBJ" \
  ../../../rtl/kvcard/crc16_slot.sv tb_crc16_slot.sv >"$OBJ.build.log" 2>&1 || { cat "$OBJ.build.log"; exit 1; }
"$OBJ/Vtb_crc16_slot"
