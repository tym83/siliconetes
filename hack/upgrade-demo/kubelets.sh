#!/usr/bin/env bash
# Moves the kubelets to the new release, one node at a time, after the control plane upgrade.
set -u
cd "$(dirname "$0")/../.."
K="kubectl --context kind-upgrade"
CPS="upgrade-control-plane upgrade-control-plane2 upgrade-control-plane3"
WORKERS="upgrade-worker upgrade-worker2"
say() { printf '\n\033[1;36m# %s\033[0m\n' "$*"; sleep 1; }
run() { printf '\033[1;33m$ %s\033[0m\n' "$*"; eval "$@"; }
say "Kubelets follow one node at a time (the skew policy allows them to lag, so this step can wait)"
for n in $CPS $WORKERS; do
  $K drain "$n" --ignore-daemonsets --delete-emptydir-data --timeout=120s > /dev/null 2>&1
  docker cp /tmp/upgrade-bin/kubelet $n:/usr/bin/kubelet
  docker exec $n systemctl restart kubelet
  $K uncordon "$n" >/dev/null
done
sleep 20
run "$K get nodes"
