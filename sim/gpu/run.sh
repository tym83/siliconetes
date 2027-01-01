#!/bin/sh
# Build and run the GPU card testbench with Verilator. OBJ overrides the build directory.
set -e
cd "$(dirname "$0")"
OBJ=${OBJ:-obj_dir}
verilator --binary --timing -Wno-fatal -Wno-lint -Wno-style --top-module tb_gpu_card -Mdir "$OBJ" \
  ../../rtl/gpu/gpu_card.sv tb_gpu_card.sv >"$OBJ.build.log" 2>&1 || { cat "$OBJ.build.log"; exit 1; }
"$OBJ/Vtb_gpu_card"
