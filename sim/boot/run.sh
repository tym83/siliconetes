#!/bin/sh
# Build and run the boot controller testbench (boot_ctrl + sha256_core) with Verilator.
# vectors.txt is produced by gen_vectors.py. OBJ overrides the build directory.
set -e
cd "$(dirname "$0")"
OBJ=${OBJ:-obj_dir}
verilator --binary --timing -Wno-fatal -Wno-lint -Wno-style --top-module tb_boot_ctrl -Mdir "$OBJ" \
  ../../rtl/sha256/sha256_core.sv ../../rtl/lms/sha256_stream.sv ../../rtl/lms/lms_verify.sv ../../rtl/boot/boot_ctrl.sv tb_boot_ctrl.sv \
  >"$OBJ.build.log" 2>&1 || { cat "$OBJ.build.log"; exit 1; }
"$OBJ/Vtb_boot_ctrl"
