#!/bin/sh
# Build and run the crc32c testbench with Verilator from any cwd. OBJ overrides the build directory.
set -e
cd "$(dirname "$0")"
OBJ=${OBJ:-obj_dir}
verilator --binary --timing -Wno-fatal --top-module tb_crc32c -Mdir "$OBJ" \
  ../../../rtl/pgcard/crc32c.sv tb_crc32c.sv >"$OBJ.build.log" 2>&1 || { cat "$OBJ.build.log"; exit 1; }
"$OBJ/Vtb_crc32c"
