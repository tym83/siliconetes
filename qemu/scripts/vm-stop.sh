#!/usr/bin/env bash
# Stops the VM and unit servers of one run started with vm.sh --keep.
. "$(dirname "$0")/env.sh"
d=$KS_RUN/$1
[ -f "$d/pids" ] && kill $(cat "$d/pids") 2>/dev/null
sleep 1; echo stopped
