#!/usr/bin/env bash
# Milestone Q3: the object store unit as a vfio-user device (pkg/store over the Verilated OSE).
# The VM boots, the firmware enables the unit, and the existing storage smoke test runs through
# the unit's etcd v3 test port while the unit is a device of the running VM. Then the VM is
# powered off and on again and the object log written by the smoke test replays during boot.
set -uo pipefail
. "$(dirname "$0")/env.sh"
S=$(dirname "$0")
J=$KS_RUN/q3-journal
rm -f "$J"
date -u
"$S/keys.sh" >/dev/null
echo "== power-on, fresh NVM object log"
"$S/vm.sh" q3 --journal "$J" --keep
cat "$KS_RUN/q3/serial.log"
echo "== QEMU sees the object store unit as a PCI device of the VM"
"$S/qmp.py" "$KS_RUN/q3/qmp.sock" hmp "info pci" | grep -v '^->\|^<-' | grep -B1 -A3 "4b53:0002"
echo "== storage smoke test through the unit's etcd v3 test port (hack/smoke)"
"$KS_BIN/smoke" 127.0.0.1:23790; echo "smoke exit code $?"
echo "== RTL statistics of the object store engine after the smoke test"
curl -s 127.0.0.1:23791/stats | python3 -m json.tool
echo "== object store server log"
cat "$KS_RUN/q3/ose.log"
"$S/vm-stop.sh" q3
echo
echo "== power cycle: the same NVM object log replays during boot"
"$S/vm.sh" q3-cycle --journal "$J" --keep
cat "$KS_RUN/q3-cycle/serial.log"
grep -h "replayed\|REPLAY" "$KS_RUN/q3-cycle/ose.log"
echo "== keys after the power cycle (hack/ectl)"
"$KS_BIN/ectl" 127.0.0.1:23790 /registry/pods/
"$S/vm-stop.sh" q3-cycle
