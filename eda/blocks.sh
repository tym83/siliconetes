#!/bin/sh
# Shared block discovery for the EDA scripts. Source it, then call block_info <block>.
# Sets TOP (module not instantiated by any other file in rtl/<block>/), FILES (all .sv there)
# and CHPARAM (parameter overrides for the ASIC tile, empty for defaults).
ROOT=${ROOT:-$(cd "$(dirname "$0")/.." && pwd)}
# list_blocks prints one unit per line: rtl/<block>/ is a unit, unless sim/<block>/ holds one
# subdirectory per module with its own testbench (rtl/pgcard: crc32c, mvcc_vis, scan_filter);
# then each module is a unit named <block>/<module>.
list_blocks() {
  for d in $(ls -d "$ROOT"/rtl/*/ | xargs -n1 basename); do
    subs=$(ls "$ROOT"/sim/"$d"/*/tb_*.sv 2>/dev/null | xargs -r -n1 dirname | xargs -r -n1 basename)
    if [ -n "$subs" ]; then for m in $subs; do echo "$d/$m"; done; else echo "$d"; fi
  done
}
# block_info <unit>: TOP, FILES, CHPARAM, SYNTH_OPTS, DEPS, TBDEPS, SIMDIR, BN (unit name usable in file names)
# Environment overrides for variants: FILES_OVERRIDE replaces the RTL file list, NAME the output name
# (used to keep earlier ose_top revisions next to the current one), EXTRA_CHPARAM sets parameters
# ("-set SIG 1" for the boot controller with the LMS verifier).
block_info() {
  _block_info "$@" || return 1
  [ -n "$FILES_OVERRIDE" ] && FILES=$FILES_OVERRIDE
  [ -n "$NAME" ] && BN=$NAME
  [ -n "$EXTRA_CHPARAM" ] && CHPARAM="chparam $EXTRA_CHPARAM $TOP"
  return 0
}
_block_info() {
  b=$1
  SIMDIR=$ROOT/sim/$b; BN=$(echo "$b" | tr / _)
  case "$b" in
    */*) d=${b%/*}; m=${b#*/}
         FILES=$ROOT/rtl/$d/$m.sv
         # modules of the same block that this module instantiates
         for f in "$ROOT"/rtl/"$d"/*.sv; do
           n=$(basename "$f" .sv)
           [ "$n" != "$m" ] && grep -qE "^[[:space:]]+$n[[:space:]]*(#|[a-z_]+[[:space:]]*\()" "$FILES" && FILES="$f $FILES"
         done
         TOP=$m; CHPARAM=""; SYNTH_OPTS=""; DEPS=""; TBDEPS=""
         return 0 ;;
  esac
  FILES=$(ls "$ROOT"/rtl/"$b"/*.sv 2>/dev/null | tr '\n' ' ')
  [ -n "$FILES" ] || { echo "no RTL in rtl/$b" >&2; return 1; }
  TOP=""
  for f in $FILES; do
    m=$(grep -oE '^[[:space:]]*module[[:space:]]+[A-Za-z0-9_]+' "$f" | awk '{print $2}' | tail -1)
    # a top is a module that no other file of the block instantiates
    if ! grep -lqE "^[[:space:]]+$m[[:space:]]*(#|[a-z_]+[[:space:]]*\()" $(echo $FILES | tr ' ' '\n' | grep -v "^$f$") /dev/null 2>/dev/null; then
      [ "$(basename "$f" .sv)" = "$m" ] && TOP=$m
    fi
  done
  # RTL defaults are the ASIC tile (ose_top: NSUB=8 KEYW=8; the emulator overrides NSUB=256 KEYW=64).
  CHPARAM=""
  # Extra `synth` options. netcard: fsm extraction turns the policy rule priority encoder into a
  # 2-million-transition FSM and fsm_map never finishes, so FSM recoding is off for that block.
  SYNTH_OPTS=""
  case "$b" in netcard) SYNTH_OPTS="-nofsm" ;; esac
  # RTL of other blocks: DEPS are synthesized into this block (boot_ctrl contains a sha256_core),
  # TBDEPS are behavioural models used only by the testbench (tb_xbus plugs gpu_card models into the slots).
  DEPS=""; TBDEPS=""
  case "$b" in
    boot|lms) DEPS="$ROOT/rtl/sha256/sha256_core.sv" ;;
    xbus) TBDEPS="$ROOT/rtl/gpu/gpu_card.sv" ;;
  esac
  FILES="$DEPS $FILES"
}
