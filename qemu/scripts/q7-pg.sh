#!/usr/bin/env bash
# The PostgreSQL card as a hot-plug device of the kube-silicon VM. kube-apiserver v1.38.0 runs with
# the VM's object store unit as its storage; the card is inserted into slot 2 with QMP device_add,
# runs its RTL self-test (crc32c block, page load into the scan filter) and starts its firmware
# (siliconetes-pgcard serve), which serves the Postgres kind of this API server and the
# PostgreSQL wire protocol on its host ports. The existing card demo (hack/pg-demo/run.sh) then
# runs unchanged: a Postgres object becomes an instance, psql connects with the credentials from
# the Secret, scans report their RTL cycles, MVCC with two sessions, WAL checksums from the
# crc32c block. After device_del the card's port is closed.
set -uo pipefail
. "$(dirname "$0")/env.sh"
. "$(dirname "$0")/lib.sh"
S=$(dirname "$0")
d=$KS_RUN/q7-pg
date -u
"$S/keys.sh" >/dev/null
rm -rf "$d"; mkdir -p "$d/pg"
echo "== power-on, then kube-apiserver on the VM's object store unit"
"$S/vm.sh" q7-pg --journal "$d/nvm.journal" --keep
"$S/apiserver.sh" start q7-pg || { "$S/vm-stop.sh" q7-pg; exit 1; }
export KUBECONFIG_DEMO=$d/kubeconfig KCTX=ks WORK=$d/pg PAUSE=0
kubectl --kubeconfig "$KUBECONFIG_DEMO" apply -f "$KS_ROOT/hack/pg-demo/manifests/postgres-crd.yaml"
kubectl --kubeconfig "$KUBECONFIG_DEMO" wait --for condition=Established crd/postgreses.siliconetes.dev --timeout=60s
mark "$d/serial.log"
"$KS_BIN/ks-vfu-pg" -socket "$d/pg0.sock" -ready tcp:127.0.0.1:15432 -- \
  "$KS_BIN/siliconetes-pgcard" serve --listen 127.0.0.1:15432 --first-port 15433 --data-dir "$WORK/data" \
  --kubeconfig "$KUBECONFIG_DEMO" --instance-host 127.0.0.1 > "$WORK/pgcard.log" 2>&1 &
echo "$(cat "$d/pids") $!" > "$d/pids"
wait_sock "$d/pg0.sock"
echo
echo "== QMP device_add: PostgreSQL card into slot 2"
card_add q7-pg pg0 2 "$d/pg0.sock"
wait_log "$d/serial.log" "card event: card ready" 30
since "$d/serial.log"
echo "== card server: RTL self-test at insertion"
grep -E "insertion|firmware started|state" "$WORK/pgcard.log"
echo
echo "== the existing PostgreSQL card demo (hack/pg-demo/run.sh) through the VM"
"$KS_ROOT/hack/pg-demo/run.sh" 2>&1 | sed 's/\x1b\[[0-9;]*m//g'
echo "-- the Postgres object and its Secret are stored in the VM's object store unit"
"$KS_BIN/ectl" 127.0.0.1:23790 /registry/siliconetes.dev/postgreses/ 2>/dev/null
"$KS_BIN/ectl" 127.0.0.1:23790 /registry/secrets/default/ 2>/dev/null
echo
echo "== QMP device_del: the card leaves slot 2"
card_del q7-pg pg0
sleep 1
since "$d/serial.log"
grep -E "stopped|removed" "$WORK/pgcard.log" | tail -3
port=$(kubectl --kubeconfig "$KUBECONFIG_DEMO" get postgres shop -o jsonpath='{.status.port}')
echo "== without the card the instance port $port is closed"
if psql -h 127.0.0.1 -p "$port" -U app -d orders -c 'SELECT 1' >/dev/null 2>&1; then echo "FAIL  psql still connects"; else echo "PASS  psql cannot connect: the card is gone"; fi
"$S/apiserver.sh" stop q7-pg
"$S/vm-stop.sh" q7-pg
