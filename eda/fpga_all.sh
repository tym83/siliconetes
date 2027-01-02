#!/bin/sh
# FPGA builds for every block: ECP5 LFE5U-85F for all, iCE40 UP5K for all (the large blocks do not fit it).
ROOT=$(cd "$(dirname "$0")/.." && pwd); cd "$ROOT"
for fam in ecp5 ice40; do
  . ./eda/blocks.sh; list_blocks | xargs -P "${JOBS:-2}" -I{} sh -c "./eda/fpga.sh {} $fam > /dev/null 2>&1 || echo '{} $fam FAILED'"
done
cat logs/eda/fpga/*.summary
