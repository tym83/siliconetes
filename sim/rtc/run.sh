#!/bin/sh
# Build and run the RTC testbench with Verilator. OBJ overrides the build directory.
set -e
cd "$(dirname "$0")"
OBJ=${OBJ:-obj_dir}
verilator --binary --timing -Wno-fatal -Wno-lint -Wno-style --top-module tb_rtc -Mdir "$OBJ" \
  ../../rtl/rtc/rtc.sv tb_rtc.sv >"$OBJ.build.log" 2>&1 || { cat "$OBJ.build.log"; exit 1; }
"$OBJ/Vtb_rtc"
