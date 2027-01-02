#!/usr/bin/env bash
# Stand guest: builds the card model, installs the Valkey CRD and starts
# siliconetes-kvcard as a controller of the cluster in $KUBECONFIG_DEMO.
# The default instance listens on 127.0.0.1:6379, instances made from Valkey
# objects on 6380 and up. Log: $WORK/kvcard.log (with --trace: one line per
# client command with its engine commands and RTL clocks).
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
. "$here/env.sh"
mkdir -p "$WORK"
command -v "$VCLI" >/dev/null || { echo "valkey-cli is missing: sudo apt-get install -y valkey-tools (or redis-tools)" >&2; exit 1; }
build_kvcard
k apply -f "$here/manifests/valkey-crd.yaml"
k wait --for condition=Established crd/valkeys.siliconetes.dev --timeout=60s
if [ -f "$WORK/kvcard.pid" ] && kill -0 "$(cat "$WORK/kvcard.pid")" 2>/dev/null; then
  kill "$(cat "$WORK/kvcard.pid")"; sleep 1
fi
nohup "$ROOT/bin/siliconetes-kvcard" serve --listen 127.0.0.1:6379 --first-port 6380 --trace \
  --kubeconfig "$KUBECONFIG_DEMO" --instance-host 127.0.0.1 >"$WORK/kvcard.log" 2>&1 &
echo $! >"$WORK/kvcard.pid"
sleep 2
tail -3 "$WORK/kvcard.log"
