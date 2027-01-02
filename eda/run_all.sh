#!/bin/sh
# Synthesis (eda/synth.sh) and gate-level simulation (eda/gls.sh) for every block in rtl/*/,
# JOBS blocks in parallel. Summaries land in logs/eda/synth/*.summary and logs/eda/gls/*.summary.
ROOT=$(cd "$(dirname "$0")/.." && pwd); cd "$ROOT"
JOBS=${JOBS:-4}
. ./eda/blocks.sh; list_blocks | \
  xargs -P "$JOBS" -I{} sh -c './eda/synth.sh {} > logs/eda/synth/{}.out 2>&1 || echo "{}: synthesis FAILED"; \
                             ./eda/gls.sh {} > logs/eda/gls/{}.out 2>&1 || echo "{}: gls FAILED"'
cat logs/eda/synth/*.summary logs/eda/gls/*.summary
