#!/usr/bin/env bash
# Milestone Q4: GPU hot-plug into the running kube-silicon VM over QMP. The card is a vfio-user
# device backed by pkg/devcard (Verilated xbus + gpu_card + evt_fabric). device_add inserts it into
# expansion slot 0, the firmware takes the PCIe hot-plug interrupt, powers the slot and enumerates
# the card; device_del presses the slot's attention button, the firmware powers the slot off and
# QEMU removes the device.
set -uo pipefail
. "$(dirname "$0")/env.sh"
S=$(dirname "$0")
d=$KS_RUN/q4
date -u
"$S/keys.sh" >/dev/null
echo "== power-on"
"$S/vm.sh" q4 --keep
"$KS_BIN/ks-vfu-gpu" -socket "$d/gpu0.sock" > "$d/gpu.log" 2>&1 &
gpid=$!
for i in $(seq 50); do [ -S "$d/gpu0.sock" ] && break; sleep 0.1; done
echo "$(cat "$d/pids") $gpid" > "$d/pids"
cat "$d/serial.log"; lines=$(wc -l < "$d/serial.log")
echo
echo "== QMP transcript: device_add (card into slot ks-slot0)"
"$S/qmp.py" "$d/qmp.sock" device_add "{\"driver\":\"vfio-user-pci\",\"id\":\"gpu0\",\"bus\":\"ks-slot0\",\"socket\":{\"path\":\"$d/gpu0.sock\",\"type\":\"unix\"}}" 3
sleep 2
echo "== console after device_add"
tail -n +$((lines+1)) "$d/serial.log"; lines=$(wc -l < "$d/serial.log")
echo "== info pci with the card"
"$S/qmp.py" "$d/qmp.sock" hmp "info pci" | grep -v '^->\|^<-' | sed -n '/device  16/,/device  17/p'
echo
echo "== QMP transcript: device_del (attention button, firmware powers the slot off)"
"$S/qmp.py" "$d/qmp.sock" device_del '{"id":"gpu0"}' 8
sleep 1
echo "== console after device_del"
tail -n +$((lines+1)) "$d/serial.log"
echo "== QMP: the device is gone"
"$S/qmp.py" "$d/qmp.sock" hmp "info pci" | grep -v '^->\|^<-' | sed -n '/device  16/,/device  17/p'
echo
echo "== GPU card server (Verilated slot, RTL cycle counts)"
cat "$d/gpu.log"
echo "== second insertion into slot 1"
"$S/qmp.py" "$d/qmp.sock" device_add "{\"driver\":\"vfio-user-pci\",\"id\":\"gpu1\",\"bus\":\"ks-slot1\",\"socket\":{\"path\":\"$d/gpu0.sock\",\"type\":\"unix\"}}" 3
sleep 2
tail -n 14 "$d/serial.log"
"$S/vm-stop.sh" q4
