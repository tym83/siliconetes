#!/bin/sh
# Build and run the yaml_lexer testbench with Verilator from any cwd. OBJ overrides the build directory.
set -e
cd "$(dirname "$0")"
OBJ=${OBJ:-obj_dir}
verilator --binary --timing -Wno-fatal --top-module tb_yaml_lexer -Mdir "$OBJ" \
  ../../rtl/yaml/yaml_lexer.sv tb_yaml_lexer.sv >"$OBJ.build.log" 2>&1 || { cat "$OBJ.build.log"; exit 1; }
"$OBJ/Vtb_yaml_lexer"
