#!/bin/sh
# Build and run the sha256_core testbench with Verilator from any cwd. OBJ overrides the build directory.
set -e
cd "$(dirname "$0")"
OBJ=${OBJ:-obj_dir}
verilator --binary --timing -Wno-fatal --top-module tb_sha256_core -Mdir "$OBJ" \
  ../../rtl/sha256/sha256_core.sv tb_sha256_core.sv >"$OBJ.build.log" 2>&1 || { cat "$OBJ.build.log"; exit 1; }
"$OBJ/Vtb_sha256_core"
