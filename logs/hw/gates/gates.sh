#!/bin/bash
# Generic gate count of every RTL unit with Yosys and no PDK: after `synth -flatten` and ABC mapping to 2-input
# gates and MUX, count all cells and the flip-flops among them (last `stat` of the log). Used for the Tiny
# Tapeout fit in hardware/README.md; a SKY130 tile holds about 1000 logic gates (tinytapeout.com/faq).
export PATH=/work/tools/oss-cad-suite/bin:$PATH
ROOT=/work/ks; . $ROOT/eda/blocks.sh
mkdir -p /work/gates && cd /work/gates
yosys -V
for u in $(list_blocks); do
  block_info $u || continue
  [ "$u" = lms ] && DEPS="$ROOT/rtl/sha256/sha256_core.sv"
  F=$(echo $DEPS $FILES | tr ' ' '\n' | awk '!s[$0]++' | tr '\n' ' ')
  timeout 600 nice yosys -q -l $BN.log -p "read_verilog -sv $F; synth -top $TOP -flatten $SYNTH_OPTS; abc -g AND,NAND,OR,NOR,XOR,XNOR,ANDNOT,ORNOT,MUX; opt_clean; tee -o $BN.stat stat" >/dev/null 2>&1
  rc=$?
  cells=$(grep -E "^ +[0-9]+ +cells$" $BN.stat | tail -1 | awk '{print $1}')
  ff=$(grep -E '\$_(S?DFF|DFFE|SDFFE|SDFFCE|ALDFF|DLATCH)' $BN.stat | awk '{s+=$1} END {print s+0}')
  echo "$u top=$TOP rc=$rc cells=$cells flipflops=$ff logic=$((cells-ff))"
done
