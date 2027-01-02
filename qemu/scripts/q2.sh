#!/usr/bin/env bash
# Milestone Q2: the boot controller runs as a vfio-user device backed by the Verilated boot_ctrl
# (SIG=1). Boot transcripts of the kube-silicon VM: a valid signed image, a tampered bundle, and
# the "computer without ..." runs (no object store unit, no NVM), plus a stuck SRAM cell.
set -uo pipefail
. "$(dirname "$0")/env.sh"
S=$(dirname "$0")
run() {
  local name=$1 title=$2; shift 2
  echo
  echo "================================================================"
  echo "== $title"
  echo "== vm.sh $name $*"
  "$S/vm.sh" "$name" "$@"
  echo "-- QEMU command line"; cat "$KS_RUN/$name/qemu.cmd"
  echo "-- console (UART of the VM)"; cat "$KS_RUN/$name/serial.log"
  echo "-- boot controller server (Verilated boot_ctrl)"; cat "$KS_RUN/$name/boot.log" 2>/dev/null || echo "(not attached)"
  echo "-- object store server (Verilated ose_top)"; cat "$KS_RUN/$name/ose.log" 2>/dev/null || echo "(not attached)"
}
date -u
echo "QEMU: $("$KS_QEMU" --version | head -1), fork commit $(git -C "$(dirname "$KS_QEMU")/.." rev-parse HEAD 2>/dev/null || cat "$KS_ROOT/QEMU_COMMIT")"
"$S/keys.sh"
rm -f "$KS_RUN/q2-journal"
run q2-valid     "1. valid signed image, first power-on (object log empty)" --journal "$KS_RUN/q2-journal"
run q2-cycle     "2. power cycle: same image, the object log written by run 1 replays" --journal "$KS_RUN/q2-journal"
run q2-tampered  "3. tampered bundle (one flipped bit, old signature): halt E8" --image "$KS_RUN/keys/tampered.nvm"
run q2-no-ose    "4. computer without the object store unit: the replay cannot run, halt E6" --no-ose
run q2-no-nvm    "5. computer without NVM, blank boot fused off: halt E2" --no-nvm --blank-fused-off
run q2-no-nvm-blank "6. computer without NVM, blank boot allowed: serves an empty object store" --no-nvm
run q2-no-boot   "7. computer without the boot controller: nothing can be verified" --no-boot
