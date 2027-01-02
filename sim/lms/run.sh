#!/bin/sh
# Build and run the LMS verifier testbench with Verilator (vectors: python3 gen_vectors.py).
set -e
cd "$(dirname "$0")"
OBJ=${OBJ:-obj_dir}
python3 gen_vectors.py >/dev/null
verilator --binary --timing -Wno-fatal -Wno-lint -Wno-style --top-module tb_lms_verify -Mdir "$OBJ" \
  ../../rtl/sha256/sha256_core.sv ../../rtl/lms/sha256_stream.sv ../../rtl/lms/lms_verify.sv tb_lms_verify.sv \
  >"$OBJ.build.log" 2>&1 || { cat "$OBJ.build.log"; exit 1; }
"$OBJ/Vtb_lms_verify"
# signed boot: boot_ctrl with SIG=1
./run_boot_sig.sh
