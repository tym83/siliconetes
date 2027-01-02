#!/usr/bin/env bash
# Starts the kube-silicon VM with its unit servers and waits until the console shows SERVING or a
# halt. Everything of one run lives in $KS_RUN/<name>: sockets, serial console, QMP, server logs.
#
#   vm.sh <name> [--no-ose] [--no-boot] [--no-rtc] [--image F] [--image-b F] [--no-nvm] [--blank-fused-off]
#                [--journal F] [--keep]
#
# The boot controller's NVM control socket is $KS_RUN/<name>/boot-ctl.sock (stage an image into a
# bank, request the bank-switch upgrade).
#
# Without --keep the VM and the servers are stopped after the boot result; with --keep they stay up
# (QMP at $KS_RUN/<name>/qmp.sock) and vm-stop.sh <name> stops them.
set -euo pipefail
. "$(dirname "$0")/env.sh"
name=$1; shift
ose=1 bootu=1 image="$KS_RUN/keys/image.nvm" imageb="" nvm=1 blankok=true journal="" keep=0 rtc=on
while [ $# -gt 0 ]; do
  case $1 in
    --no-ose) ose=0;; --no-boot) bootu=0;; --image) image=$2; shift;; --no-nvm) nvm=0;;
    --image-b) imageb=$2; shift;; --no-rtc) rtc=off;;
    --blank-fused-off) blankok=false;; --journal) journal=$2; shift;; --keep) keep=1;;
    *) echo "unknown option $1" >&2; exit 2;;
  esac; shift
done
d=$KS_RUN/$name
mkdir -p "$d"
: > "$d/serial.log"; rm -f "$d/serial.log.mark"
pids=()
dev=()
if [ $bootu = 1 ]; then
  a=(-socket "$d/boot.sock" -otp "$KS_RUN/keys/machine.otp" -otp-blank-ok=$blankok -ctl "$d/boot-ctl.sock")
  if [ $nvm = 1 ]; then a+=(-image "$image"); else a+=(-no-nvm); fi
  [ -n "$imageb" ] && a+=(-image-b "$imageb")
  "$KS_BIN/ks-vfu-boot" "${a[@]}" > "$d/boot.log" 2>&1 & pids+=($!)
  dev+=(-device "{\"driver\":\"vfio-user-pci\",\"id\":\"boot\",\"bus\":\"pcie.0\",\"addr\":\"0x1\",\"socket\":{\"path\":\"$d/boot.sock\",\"type\":\"unix\"}}")
fi
if [ $ose = 1 ]; then
  "$KS_BIN/ks-vfu-ose" -socket "$d/ose.sock" -journal "$journal" -listen 127.0.0.1:23790 -stats 127.0.0.1:23791 > "$d/ose.log" 2>&1 & pids+=($!)
  dev+=(-device "{\"driver\":\"vfio-user-pci\",\"id\":\"ose\",\"bus\":\"pcie.0\",\"addr\":\"0x2\",\"socket\":{\"path\":\"$d/ose.sock\",\"type\":\"unix\"}}")
fi
for s in boot ose; do
  for i in $(seq 50); do [ ! -e "$d/$s.log" ] || [ -S "$d/$s.sock" ] && break; sleep 0.1; done
done
cmd=("$KS_QEMU" -M kube-silicon,rtc=$rtc -bios "$KS_FW" -display none -monitor none
     -serial "file:$d/serial.log" -qmp "unix:$d/qmp.sock,server=on,wait=off" "${dev[@]}")
printf '%q ' "${cmd[@]}" > "$d/qemu.cmd"; echo >> "$d/qemu.cmd"
"${cmd[@]}" > "$d/qemu.log" 2>&1 & qpid=$!
echo "$qpid ${pids[*]}" > "$d/pids"
res=timeout
for i in $(seq 600); do
  if grep -q "SERVING" "$d/serial.log"; then res=serving; break; fi
  if grep -q "the machine stays halted" "$d/serial.log"; then res=halted; break; fi
  kill -0 $qpid 2>/dev/null || { res=qemu-exited; break; }
  sleep 0.2
done
sleep 1
echo "result: $res"
if [ $keep = 0 ]; then
  kill $qpid 2>/dev/null || true; wait $qpid 2>/dev/null || true
  for p in "${pids[@]}"; do kill $p 2>/dev/null || true; done
  wait 2>/dev/null || true
fi
