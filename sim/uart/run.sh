#!/bin/sh
# Build and run the UART testbench with Verilator. OBJ overrides the build directory.
set -e
cd "$(dirname "$0")"
OBJ=${OBJ:-obj_dir}
verilator --binary --timing -Wno-fatal -Wno-lint -Wno-style --top-module tb_uart -Mdir "$OBJ" \
  ../../rtl/uart/uart.sv tb_uart.sv >"$OBJ.build.log" 2>&1 || { cat "$OBJ.build.log"; exit 1; }
"$OBJ/Vtb_uart"
