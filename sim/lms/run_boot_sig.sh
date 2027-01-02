#!/bin/sh
# boot_ctrl with SIG=1 (LMS-signed boot image); scenarios from gen_boot_sig.py.
set -e
cd "$(dirname "$0")"
OBJ=${OBJ:-obj_boot_sig}
python3 gen_boot_sig.py
verilator --binary --timing -Wno-fatal -Wno-lint -Wno-style --top-module tb_boot_sig -Mdir "$OBJ" \
  ../../rtl/sha256/sha256_core.sv ../../rtl/lms/sha256_stream.sv ../../rtl/lms/lms_verify.sv \
  ../../rtl/boot/boot_ctrl.sv tb_boot_sig.sv >"$OBJ.build.log" 2>&1 || { cat "$OBJ.build.log"; exit 1; }
"$OBJ/Vtb_boot_sig"
