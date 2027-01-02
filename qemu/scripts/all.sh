#!/usr/bin/env bash
# Runs the milestones that need only the VM in a row, with the host environment first, so one
# transcript shows where the VM ran: Q2 (boot scenarios), Q3 (object store), Q4 (GPU hot-plug),
# Q6 (interrupts) and Q8 (upgrade as an NVM bank switch).
set -uo pipefail
. "$(dirname "$0")/env.sh"
S=$(dirname "$0")
echo "== host of the kube-silicon VM"
date -u; uname -a; echo "CPUs: $(nproc)"; free -m | head -2
[ -r /sys/class/dmi/id/product_name ] && echo "DMI product: $(cat /sys/class/dmi/id/product_name) / $(cat /sys/class/dmi/id/sys_vendor)"
echo "QEMU: $KS_QEMU ($("$KS_QEMU" --version | head -1))"
for q in ${KS_MILESTONES:-q2 q3 q4 q6 q8}; do
  echo; echo "################################ $q"; "$S/$q.sh"
done
