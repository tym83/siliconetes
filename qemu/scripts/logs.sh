#!/usr/bin/env bash
# Regenerates the milestone transcripts in logs/qemu/ (docs/qemu-machine.md, "Milestone logs"):
#   logs.sh [milestone...]   default: everything, in order, and the recording last
# Milestones: q1 q2 q3 q4 q6 q7-net q7-gitops q7-pg q8 without record
set -uo pipefail
. "$(dirname "$0")/env.sh"
S=$(dirname "$0")
L=$KS_ROOT/logs/qemu
mkdir -p "$L"
declare -A out=([q1]=q1-machine [q2]=q2-boot-scenarios [q3]=q3-object-store [q4]=q4-gpu-hotplug
  [q6]=q6-interrupts [q7-net]=q7-netcard [q7-gitops]=q7-gitops [q7-pg]=q7-pgcard [q8]=q8-upgrade)
for m in ${@:-q1 q2 q3 q4 q6 q7-net q7-gitops q7-pg q8 without record}; do
  case $m in
    without) for p in net gitops pg gpu rtc ose; do "$S/without.sh" $p > "$L/without-$p.log" 2>&1; done;;
    record) "$S/record.sh" "$L/machine-demo" > "$L/.record.out" 2>&1;;
    *) "$S/$m.sh" > "$L/${out[$m]}.log" 2>&1;;
  esac
  echo "$(date -u +%H:%M:%S) $m done"
done
