#!/usr/bin/env bash
# Milestone Q1: the fork builds qemu-system-riscv32 with machine kube-silicon, the boot ROM
# firmware boots and prints its banner, and the monitor shows the bus (info qtree, info pci).
set -uo pipefail
. "$(dirname "$0")/env.sh"
S=$(dirname "$0")
echo "== QEMU fork"
git -C "$(dirname "$KS_QEMU")/.." log -1 --format='%H %s' ; git -C "$(dirname "$KS_QEMU")/.." remote get-url origin 2>/dev/null
"$KS_QEMU" --version | head -1
echo "== machine types"
"$KS_QEMU" -machine help | grep -i kube
echo "== -kernel is refused"
"$KS_QEMU" -M kube-silicon -display none -kernel /etc/hostname 2>&1
echo "== firmware"
ls -l "$KS_FW"; riscv64-unknown-elf-readelf -h "$KS_ROOT/qemu/firmware/firmware.elf" | grep -E "Class|Machine|Entry"
echo "== boot with the boot controller and object store units"
"$S/vm.sh" q1 --keep
echo "== console (serial)"
cat "$KS_RUN/q1/serial.log"
echo "== info qtree"
"$S/qmp.py" "$KS_RUN/q1/qmp.sock" hmp "info qtree" | grep -v '^->\|^<-'
echo "== info pci"
"$S/qmp.py" "$KS_RUN/q1/qmp.sock" hmp "info pci" | grep -v '^->\|^<-'
echo "== PCIe capability register of each unit (bits 7:4 = device/port type; 9 = root-complex integrated endpoint)"
for dev in 1 2; do
  addr=$(printf '0x%x' $((0x30000000 + (dev << 15) + 0x42)))
  echo "00:0$dev.0 @ $addr: $("$S/qmp.py" "$KS_RUN/q1/qmp.sock" hmp "xp /1hx $addr" | grep -v '^->\|^<-')"
done
"$S/vm-stop.sh" q1
