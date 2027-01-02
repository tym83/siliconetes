#!/usr/bin/env bash
# "The computer without ...": one run of the kube-silicon VM with one part missing, and the same
# checklist of what the machine does in every run, so the transcript shows what still works and
# what stops.
#   without.sh net|gitops|pg|gpu|rtc|ose
# Parts and where they sit: network card in slot 0, GitOps card in slot 1, PostgreSQL card in
# slot 2, GPU in slot 3, the RTC on the board (-M kube-silicon,rtc=off removes it), the object
# store engine as a unit on pcie.0. The Kubernetes API is kube-apiserver v1.38.0 on the object
# store unit (apiserver.sh).
set -uo pipefail
. "$(dirname "$0")/env.sh"
. "$(dirname "$0")/lib.sh"
S=$(dirname "$0")
part=$1
name=without-$part
d=$KS_RUN/$name
date -u
"$S/keys.sh" >/dev/null
rm -rf "$d"; mkdir -p "$d"
declare -A result
note() { result[$1]=$2; printf '%-8s %s\n' "$2" "$1"; }
has() { [ "$part" != "$1" ]; }
case $part in
  net) what="the network card";; gitops) what="the GitOps card";; pg) what="the PostgreSQL card";;
  gpu) what="the GPU";; rtc) what="the real-time clock";; ose) what="the object store engine";;
  *) echo "usage: without.sh net|gitops|pg|gpu|rtc|ose"; exit 2;;
esac
echo "################ the computer without $what"
opts=(--journal "$d/nvm.journal" --keep)
has rtc || opts+=(--no-rtc)
has ose || opts+=(--no-ose)
echo "== power-on"
"$S/vm.sh" $name "${opts[@]}"
grep -E "RTC|unit:|HALT|SERVING|halted with|stays halted|interrupts during" "$d/serial.log"
mark "$d/serial.log"
if grep -q SERVING "$d/serial.log"; then note "signed boot to SERVING" works; else note "signed boot to SERVING" stops; fi

echo; echo "== storage: the existing smoke test through the object store unit's test port (key prefix /smoke/registry, away from the API objects)"
if timeout 60 "$KS_BIN/smoke" 127.0.0.1:23790 /smoke/registry 2>/dev/null | grep -E "SMOKE PASS"; then note "object storage" works
else echo "(no answer on 127.0.0.1:23790)"; note "object storage" stops; fi

echo; echo "== Kubernetes API: kube-apiserver on the object store unit"
api=0
if timeout 150 "$S/apiserver.sh" start $name && kubectl --kubeconfig "$d/kubeconfig" get ns; then api=1; note "Kubernetes API" works
else note "Kubernetes API" stops; fi
K() { kubectl --kubeconfig "$d/kubeconfig" "$@"; }

echo; echo "== lease expiry: a key written with a 2-second lease, read again after 5 seconds"
if timeout 20 "$KS_BIN/ectl" 127.0.0.1:23790 put /registry/leases/demo/holder node-1 2 2>/dev/null; then
  sleep 5
  if "$KS_BIN/ectl" 127.0.0.1:23790 get /registry/leases/demo/holder 2>/dev/null; then
    echo "the key outlived its lease"; note "lease expiry" stops
  else note "lease expiry" works; fi
else echo "(the object store does not answer)"; note "lease expiry" stops; fi

echo; echo "== GPU: hot-plug into slot 3"
if has gpu; then
  "$KS_BIN/ks-vfu-gpu" -socket "$d/gpu.sock" > "$d/gpu.log" 2>&1 & echo "$(cat "$d/pids") $!" > "$d/pids"
  wait_sock "$d/gpu.sock"; card_add $name gpu0 3 "$d/gpu.sock"
  if wait_log "$d/serial.log" "10de:2330" 15; then since "$d/serial.log" | grep -E "slot 3|10de|GPU"; note "GPU hot-plug" works
  else since "$d/serial.log"; echo "the firmware did not take the hot-plug event"; note "GPU hot-plug" stops; fi
else
  echo "no GPU in the machine"; "$S/qmp.py" "$d/qmp.sock" hmp "info pci" | grep -c "10de:2330" | sed 's/^/GPU functions on the bus: /'
  note "GPU hot-plug" stops
fi

echo; echo "== network card: pod network, NetworkPolicy and Service address (slot 0)"
ctr=ks-$name
docker rm -f $ctr >/dev/null 2>&1
net_setup $ctr "$d"
trap 'docker kill '$ctr' >/dev/null 2>&1 || true' EXIT
if has net; then
  net_card_start $ctr "$d"; card_add $name net0 0 "$d/net0.sock"
  wait_log "$d/serial.log" "slot 0: card event: card ready" 30 && since "$d/serial.log" | grep "slot 0: card event"
fi
ok=0
net_try $ctr client http://10.96.5.5/ ok && net_try $ctr intruder http://10.244.1.5:8080/ fail && ok=1
if [ $ok = 1 ]; then note "NetworkPolicy and Services" works; else note "NetworkPolicy and Services" stops; fi

echo; echo "== GitOps card: a git repository applied to the API (slot 1)"
REPO=$d/repo; mkdir -p "$REPO/apps"
git -C "$REPO" init -q -b main; git -C "$REPO" config user.email demo@siliconetes.dev; git -C "$REPO" config user.name demo
printf 'apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: from-git\n  namespace: default\ndata:\n  greeting: hello from git\n' > "$REPO/apps/cm.yaml"
git -C "$REPO" add -A; git -C "$REPO" commit -qm "config from git"
if has gitops && [ $api = 1 ]; then
  KUBECONFIG=$d/kubeconfig "$KS_BIN/ks-vfu-gitops" -socket "$d/gitops.sock" -info "GitOps card: repository repo, branch main" -- \
    "$KS_BIN/siliconetes-gitops" --repo "$REPO" --path apps --name demo --cache "$d/cache" --interval 2s > "$d/gitops.log" 2>&1 &
  echo "$(cat "$d/pids") $!" > "$d/pids"
  wait_sock "$d/gitops.sock"; card_add $name gitops0 1 "$d/gitops.sock"
  wait_log "$d/serial.log" "slot 1: card event: card ready" 30 && since "$d/serial.log" | grep "slot 1: card event"
fi
ok=0
if [ $api = 1 ]; then for i in $(seq 20); do K get cm from-git >/dev/null 2>&1 && { ok=1; break; }; sleep 1; done; fi
if [ $ok = 1 ]; then K get cm from-git; note "GitOps from a git repository" works
else echo "ConfigMap from-git is not in the API after 20 s"; note "GitOps from a git repository" stops; fi

echo; echo "== PostgreSQL card: a Postgres object becomes a database (slot 2)"
ok=0
if [ $api = 1 ]; then
  K apply -f "$KS_ROOT/hack/pg-demo/manifests/postgres-crd.yaml" >/dev/null
  K wait --for condition=Established crd/postgreses.siliconetes.dev --timeout=60s >/dev/null
  K apply -f "$KS_ROOT/hack/pg-demo/manifests/example-postgres.yaml" >/dev/null
fi
if has pg && [ $api = 1 ]; then
  mkdir -p "$d/pg"
  "$KS_BIN/ks-vfu-pg" -socket "$d/pg.sock" -ready tcp:127.0.0.1:15432 -- "$KS_BIN/siliconetes-pgcard" serve \
    --listen 127.0.0.1:15432 --first-port 15433 --data-dir "$d/pg/data" --kubeconfig "$d/kubeconfig" \
    --instance-host 127.0.0.1 > "$d/pg/pgcard.log" 2>&1 &
  echo "$(cat "$d/pids") $!" > "$d/pids"
  wait_sock "$d/pg.sock"; card_add $name pg0 2 "$d/pg.sock"
  wait_log "$d/serial.log" "slot 2: card event: card ready" 30 && since "$d/serial.log" | grep "slot 2: card event"
fi
if [ $api = 1 ] && K wait --for=jsonpath='{.status.phase}'=Ready postgres/shop --timeout=30s >/dev/null 2>&1; then
  port=$(K get postgres shop -o jsonpath='{.status.port}')
  PGPASSWORD=$(K get secret shop-credentials -o jsonpath='{.data.app}' | base64 -d) \
    psql -h 127.0.0.1 -p "$port" -U app -d orders -Atc "SELECT 'psql on the card: ' || version()" && ok=1
fi
if [ $ok = 1 ]; then note "PostgreSQL databases" works
else [ $api = 1 ] && K get postgres shop 2>&1 | tail -1; note "PostgreSQL databases" stops; fi

echo; echo "== console since power-on"
since "$d/serial.log" | tail -5
echo
echo "################ summary: the computer without $what"
for c in "signed boot to SERVING" "object storage" "Kubernetes API" "lease expiry" "GPU hot-plug" \
         "NetworkPolicy and Services" "GitOps from a git repository" "PostgreSQL databases"; do
  printf '  %-7s %s\n' "${result[$c]}" "$c"
done
for id in net0 gitops0 pg0 gpu0; do card_del $name $id >/dev/null 2>&1; done
"$S/apiserver.sh" stop $name >/dev/null
"$S/vm-stop.sh" $name >/dev/null
docker kill $ctr >/dev/null 2>&1
