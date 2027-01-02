#!/usr/bin/env bash
# Upgrade as an NVM bank switch. Bank A holds release 1.0.0; release 1.1.0 is staged into bank B
# through the boot controller's NVM control port, and the upgrade request reaches the firmware as
# the boot controller's MSI. The firmware stops intake, drains the object store, switches the
# bank; the Verilated boot_ctrl measures the new bank and verifies its LMS signature, the object
# log replays into the engine with the geometry of the new manifest, and the units reopen.
# Three runs: a successful switch to 1.1.0, a tampered bank that is rejected with E8 and falls
# back, and a rollback to 1.0.0. The storage smoke test and the keys written before the first
# switch are checked after each of them.
set -uo pipefail
. "$(dirname "$0")/env.sh"
. "$(dirname "$0")/lib.sh"
S=$(dirname "$0")
d=$KS_RUN/q8
k=$KS_RUN/keys
date -u
"$S/keys.sh" >/dev/null
rm -rf "$d"; mkdir -p "$d"
echo "== images: release 1.0.0 in bank A, release 1.1.0 to be staged into bank B"
for f in image.nvm image-1.1.0.nvm; do
  printf '%s: ' "$f"; "$KS_BIN/ks-image" show -in "$k/$f" | grep -aE "^  version:|cfg0|cfg1" | sed 's/#.*//' | tr -s ' ' | tr '\n' ' '; echo
done
echo
echo "== power-on from bank A with a persistent NVM object log"
"$S/vm.sh" q8 --journal "$d/nvm.journal" --keep
grep -E "NVM bank|release version|cfg0|cfg1|SERVING|interrupts during" "$d/serial.log"
mark "$d/serial.log"
run=0
check() { # check <title>: storage smoke test (own key prefix per run) and the keys written before the first switch
  run=$((run + 1))
  echo "-- $1: storage smoke test (key prefix /smoke$run/registry)"
  "$KS_BIN/smoke" 127.0.0.1:23790 /smoke$run/registry 2>/dev/null | grep -E "^FAIL|SMOKE"
  echo "-- $1: keys written before the first switch"
  for i in 1 2 3; do "$KS_BIN/ectl" 127.0.0.1:23790 get "/registry/configmaps/default/before-upgrade-$i"; done
  "$KS_BIN/ectl" 127.0.0.1:23790 / 2>/dev/null | head -1
}
echo
echo "== before the upgrade: write three keys and run the storage smoke test"
for i in 1 2 3; do "$KS_BIN/ectl" 127.0.0.1:23790 put "/registry/configmaps/default/before-upgrade-$i" "value-$i"; done
check "release 1.0.0, bank A"
upgrade() { # upgrade <bank> <image> <title>
  echo
  echo "################################ $3"
  echo "-- host: stage $(basename "$2") into bank $1 and request the switch"
  ctl q8 POST "stage?bank=$1" "$2"
  ctl q8 POST "upgrade?bank=$1"
  wait_log "$d/serial.log" "upgrade (done|rolled back)|failed as well" 120
  sleep 1
  echo "-- console"
  since "$d/serial.log"
  echo "-- boot controller status"
  ctl q8 GET status
}
upgrade B "$k/image-1.1.0.nvm" "1. upgrade: bank B with release 1.1.0"
check "release 1.1.0, bank B"
upgrade A "$k/tampered.nvm" "2. tampered image in bank A (one flipped bit): rejected with E8, fallback to bank B"
check "after the rejected bank"
upgrade A "$k/image.nvm" "3. rollback: release 1.0.0 into bank A"
check "release 1.0.0 again, bank A"
echo
echo "== object store unit log (drain, rebuild from the object log, test port)"
grep -E "DRAIN|REPLAY|geometry|disabled|enabled|CLOCK" "$d/ose.log"
echo "== boot controller log (bank switches, RTL sequencer)"
grep -E "ctl:|SWITCH_BANK|POWER_ON|halted|SERVING" "$d/boot.log"
"$S/vm-stop.sh" q8
