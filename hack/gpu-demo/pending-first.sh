#!/usr/bin/env bash
# Stand guest, right after setup.sh (fresh logs): the pod is created first and waits Pending without a
# device; then the card is plugged. This measures ResourceSlice -> allocation -> binding -> Running
# without any script pause in between. Output: $WORK/timing-pending-first.txt
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
. "$here/env.sh"
k create namespace "$NS" --dry-run=client -o yaml | k apply -f - >/dev/null
k apply -f "$here/gpu-job.yaml"
sleep 5
k -n "$NS" get pod gpu-job
card plug
k -n "$NS" wait --for=condition=Ready pod/gpu-job --timeout=120s
k -n "$NS" delete pod gpu-job --wait=true
card unplug
sleep 2
docker cp "$NODE":/var/log/siliconetes-devd.log "$WORK/devd-pending-first.log"
cp "$WORK/trace.log" "$WORK/trace-pending-first.log"
"$DEVD_BIN" timing "$WORK/devd-pending-first.log" "$WORK/trace-pending-first.log" > "$WORK/timing-pending-first.txt"
cat "$WORK/timing-pending-first.txt"
