#!/usr/bin/env bash
# Milestone Q6: interrupts. Every unit and card has an MSI capability and every root port MSI-X;
# the firmware points them at the board's MSI doorbell (0x0c400000, PLIC source 12) and sleeps in
# wfi. The transcript shows the eventfds QEMU bound in the unit servers, the boot in which every
# unit command completed with an MSI and the 2 s watchdog never fired, the doorbell's message
# counter read over QMP, and a GPU hot-plug whose events arrive as MSI-X of the root port.
set -uo pipefail
. "$(dirname "$0")/env.sh"
. "$(dirname "$0")/lib.sh"
S=$(dirname "$0")
d=$KS_RUN/q6
date -u
"$S/keys.sh" >/dev/null
echo "== power-on"
"$S/vm.sh" q6 --keep
echo "== console"
cat "$d/serial.log"
mark "$d/serial.log"
echo
echo "== unit servers: QEMU bound an eventfd to MSI vector 0 (irq index 1) when the firmware enabled MSI"
grep -h "irq index 1\|MSI" "$d/boot.log" "$d/ose.log"
echo
echo "== MSI capability of the units in configuration space (ECAM), read over QMP"
for dev in 1 2; do
  base=$((0x30000000 + (dev << 15)))
  ctl=$("$S/qmp.py" "$d/qmp.sock" hmp "xp /1wx $((base + 0x80))" | grep -v '^->\|^<-' | awk '{print $2}')
  addr=$("$S/qmp.py" "$d/qmp.sock" hmp "xp /1wx $((base + 0x84))" | grep -v '^->\|^<-' | awk '{print $2}')
  data=$("$S/qmp.py" "$d/qmp.sock" hmp "xp /1hx $((base + 0x88))" | grep -v '^->\|^<-' | awk '{print $2}')
  echo "00:0$dev.0: MSI header $ctl (id 05, control bit 16 = enabled), address $addr, data $data"
done
echo "== MSI doorbell registers"
for r in 0x04:PENDING 0x0c:ENABLE 0x10:COUNT; do
  printf '%-8s ' "${r#*:}"; "$S/qmp.py" "$d/qmp.sock" hmp "xp /1wx $((0x0c400000 + ${r%%:*}))" | grep -v '^->\|^<-'
done
echo
echo "== GPU hot-plug: the root port of slot 0 signals with MSI-X vector 16"
"$KS_BIN/ks-vfu-gpu" -socket "$d/gpu0.sock" > "$d/gpu.log" 2>&1 & echo "$(cat "$d/pids") $!" > "$d/pids"
wait_sock "$d/gpu0.sock"
card_add q6 gpu0 0 "$d/gpu0.sock"
wait_log "$d/serial.log" "card interrupts" 15
since "$d/serial.log" | grep -v "rtl cycles\] +"
card_del q6 gpu0
sleep 1
since "$d/serial.log"
echo "== MSI-X table of the root port of slot 0 (BAR0), read over QMP"
bar=$("$S/qmp.py" "$d/qmp.sock" hmp "info pci" | grep -v '^->\|^<-' | sed -n '/device  16/,/device  17/p' | grep -o 'BAR0: 32 bit memory at 0x[0-9a-f]*' | awk '{print $NF}')
"$S/qmp.py" "$d/qmp.sock" hmp "xp /4wx $bar" | grep -v '^->\|^<-' | sed 's/$/   (address lo, address hi, data, vector control)/'
echo "== doorbell message counter after the hot-plug"
printf '%-8s ' COUNT; "$S/qmp.py" "$d/qmp.sock" hmp "xp /1wx 0x0c400010" | grep -v '^->\|^<-'
"$S/vm-stop.sh" q6
