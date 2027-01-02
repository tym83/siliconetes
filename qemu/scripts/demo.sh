#!/usr/bin/env bash
# The kube-silicon VM in one take, for the asciinema recording (record.sh): power-on, the signed
# boot verified in RTL, GPU hot-plug with device_add and device_del, and the upgrade as an NVM bank
# switch. Captions are in English.
set -uo pipefail
. "$(dirname "$0")/env.sh"
. "$(dirname "$0")/lib.sh"
S=$(dirname "$0")
d=$KS_RUN/demo
P=${PAUSE:-2}
say() { printf '\n\033[1;36m# %s\033[0m\n' "$*"; sleep "$P"; }
run() { printf '\033[1;32m$\033[0m %s\n' "$*"; eval "$@"; sleep 1; }
show() { # show <seconds>: the console lines that arrived after the mark, as they arrive
  local end=$((SECONDS + $1))
  while [ $SECONDS -lt $end ]; do since "$d/serial.log" | sed 's/^/  /'; sleep 0.3; done
  since "$d/serial.log" | sed 's/^/  /'
}
"$S/keys.sh" >/dev/null
rm -rf "$d"; mkdir -p "$d"; : > "$d/serial.log"; mark "$d/serial.log"
clear
say "kube-silicon: a Kubernetes computer as a QEMU machine. No OS, no kernel: one RV32 core runs a boot ROM"
run "$KS_QEMU -machine help | grep kube-silicon"
say "The units are vfio-user devices served by Go processes with Verilated RTL behind them"
run "ls $KS_BIN | grep ks-vfu"
say "Power on: the boot controller measures the NVM image and checks its LMS signature in RTL"
"$S/vm.sh" demo --journal "$d/nvm.journal" --keep >/dev/null &
sleep 0.5
printf '\033[1;32m$\033[0m %s\n' "qemu-system-riscv32 -M kube-silicon -bios firmware.bin -device vfio-user-pci,socket=boot.sock -device vfio-user-pci,socket=ose.sock ..."
show 5
wait
say "The storage smoke test talks to the object store unit inside the running VM"
run "$KS_BIN/smoke 127.0.0.1:23790 2>/dev/null | tail -4"
say "Hot-plug: a GPU card into expansion slot 0 with QMP device_add"
"$KS_BIN/ks-vfu-gpu" -socket "$d/gpu0.sock" > "$d/gpu.log" 2>&1 & echo "$(cat "$d/pids") $!" > "$d/pids"
wait_sock "$d/gpu0.sock"
run "card_add demo gpu0 0 $d/gpu0.sock"
show 3
say "device_del presses the attention button; the firmware powers the slot off"
run "card_del demo gpu0"
show 1
say "Upgrade: stage release 1.1.0 into NVM bank B and ask for the switch"
run "$KS_BIN/ks-image show -in $KS_RUN/keys/image-1.1.0.nvm | grep -aE '^  version|cfg0|cfg1'"
run "ctl demo POST 'stage?bank=B' $KS_RUN/keys/image-1.1.0.nvm"
run "ctl demo POST 'upgrade?bank=B'"
show 4
say "The object store kept its data across the switch"
run "$KS_BIN/smoke 127.0.0.1:23790 /after-upgrade/registry 2>/dev/null | tail -2"
say "A tampered image is rejected with E8, and the machine falls back to the bank it came from"
run "ctl demo POST 'stage?bank=A' $KS_RUN/keys/tampered.nvm"
run "ctl demo POST 'upgrade?bank=A'"
show 4
run "ctl demo GET status"
"$S/vm-stop.sh" demo >/dev/null
say "Done: every log line marked [rtl cycles] came from Verilated RTL"
sleep "$P"
