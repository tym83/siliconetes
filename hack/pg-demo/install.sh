#!/usr/bin/env bash
# Stand guest: builds the card firmware, installs the Postgres CRD and starts
# siliconetes-pgcard as a controller of the cluster in $KUBECONFIG_DEMO.
# The default instance listens on 127.0.0.1:5432, instances made from Postgres
# objects on 5433 and up. Log: $WORK/pgcard.log
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
. "$here/env.sh"
mkdir -p "$WORK"
command -v psql >/dev/null || { echo "psql is missing: sudo apt-get install -y postgresql-client" >&2; exit 1; }
make -C "$ROOT/emu/pgcard"
(cd "$ROOT/cmd/siliconetes-pgcard" && GOFLAGS=-mod=mod go build -o "$ROOT/bin/siliconetes-pgcard" .)
k apply -f "$here/manifests/postgres-crd.yaml"
k wait --for condition=Established crd/postgreses.siliconetes.dev --timeout=60s
if [ -f "$WORK/pgcard.pid" ] && kill -0 "$(cat "$WORK/pgcard.pid")" 2>/dev/null; then
  kill "$(cat "$WORK/pgcard.pid")"; sleep 1
fi
nohup "$ROOT/bin/siliconetes-pgcard" serve --listen 127.0.0.1:5432 --first-port 5433 \
  --data-dir "$WORK/data" --kubeconfig "$KUBECONFIG_DEMO" --instance-host 127.0.0.1 \
  >"$WORK/pgcard.log" 2>&1 &
echo $! >"$WORK/pgcard.pid"
sleep 2
tail -3 "$WORK/pgcard.log"
