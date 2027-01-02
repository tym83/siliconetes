#!/usr/bin/env bash
# Stand guest: installs siliconetes-devd into the worker node container and starts it there (device card
# firmware + kubelet DRA plugin of that node), then starts the watch trace on the guest.
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
. "$here/env.sh"
mkdir -p "$WORK"
# pre-pull the pod image on the node so that image pull time stays out of the pod start measurement
# (kind load fails on multi-platform images here: "content digest ... not found")
docker exec "$NODE" crictl pull "docker.io/library/$IMAGE" >/dev/null
kind get kubeconfig --internal --name "$CLUSTER" > "$WORK/kubeconfig.internal"
kind get kubeconfig --name "$CLUSTER" > "$WORK/kubeconfig"
docker cp "$DEVD_BIN" "$NODE":/usr/local/bin/siliconetes-devd
docker cp "$WORK/kubeconfig.internal" "$NODE":/etc/siliconetes-devd.kubeconfig
docker exec "$NODE" sh -c 'pkill -f "[s]iliconetes-devd run"; sleep 1; : > /var/log/siliconetes-devd.log'
docker exec -d "$NODE" sh -c "siliconetes-devd run --node $NODE --kubeconfig /etc/siliconetes-devd.kubeconfig \
  --log /var/log/siliconetes-devd.log >/var/log/siliconetes-devd.out 2>&1"
pkill -f '[s]iliconetes-devd trace' || true
: > "$WORK/trace.log"
nohup "$DEVD_BIN" trace --kubeconfig "$WORK/kubeconfig" --namespace "$NS" --log "$WORK/trace.log" \
  >/dev/null 2>&1 &
for i in $(seq 30); do
  docker exec "$NODE" siliconetes-devd ctl status >/dev/null 2>&1 && break
  sleep 1
done
docker exec "$NODE" grep -E 'started|kubelet-plugin' /var/log/siliconetes-devd.log
k get deviceclasses
