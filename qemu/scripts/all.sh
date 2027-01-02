#!/usr/bin/env bash
# Runs milestones Q2 (boot scenarios), Q3 (object store) and Q4 (GPU hot-plug) in a row, with the
# host environment first, so one transcript shows where the VM ran.
set -uo pipefail
. "$(dirname "$0")/env.sh"
S=$(dirname "$0")
echo "== host of the kube-silicon VM"
date -u; uname -a; echo "CPUs: $(nproc)"; free -m | head -2
[ -r /sys/class/dmi/id/product_name ] && echo "DMI product: $(cat /sys/class/dmi/id/product_name) / $(cat /sys/class/dmi/id/sys_vendor)"
echo "QEMU: $KS_QEMU ($("$KS_QEMU" --version | head -1))"
for q in q2 q3 q4; do
  echo; echo "################################ $q"; "$S/$q.sh"
done
