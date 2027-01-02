#!/usr/bin/env bash
# Runs on the workstation: copies the results of the live runs from the stand guest into
# logs/netcard/live/ and renders the demo cast to a GIF.
#   hack/netcard-demo/collect.sh [E2E_RUN_NAME...]
set -euo pipefail
root="$(cd "$(dirname "$0")/../.." && pwd)"
gx="$root/hack/stand/gx.sh"
out="$root/logs/netcard/live"
mkdir -p "$out"
for n in silicon-control-plane silicon-worker silicon-worker2; do
  "$gx" "docker exec $n cat /var/log/siliconetes-netcard/firmware.log" > "$out/firmware-$n.log" || true
  "$gx" "docker exec $n sh -c 'wc -l < /var/log/siliconetes-netcard/flows.jsonl; tail -n 2000 /var/log/siliconetes-netcard/flows.jsonl'" \
    > "$out/flows-$n.jsonl" || true
  "$gx" "docker exec $n siliconetes-netcard stat --flows 0 --all-rules" > "$out/stat-$n.txt" 2>&1 || true
done
for r in "$@"; do
  "$gx" "cat ~/netcard-demo/e2e-$r/e2e.log" > "$out/e2e-$r.log"
  "$gx" "cat ~/netcard-demo/e2e-$r/junit.xml" > "$out/e2e-$r.junit.xml"
done
if "$gx" 'test -f ~/netcard-demo/netcard-demo.cast'; then
  "$gx" 'cat ~/netcard-demo/netcard-demo.cast' > "$out/netcard-demo.cast"
  agg --font-size 14 "$out/netcard-demo.cast" "$out/netcard-demo.gif"
fi
ls -la "$out"
