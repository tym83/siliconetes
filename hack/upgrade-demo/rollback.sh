#!/usr/bin/env bash
# Rollback of the firmware to the previous release: the control plane goes back to the manifests
# kubeadm kept, and the chip powers up from bank A (the NVM image taken before the upgrade), because
# the new release may already have written objects the old one cannot read.
set -u
cd "$(dirname "$0")/../.."
ROOT=$PWD
LOG=$ROOT/logs/upgrade
K="kubectl --context kind-upgrade"
say() { printf '\n\033[1;36m# %s\033[0m\n' "$*"; sleep 1; }
run() { printf '\033[1;33m$ %s\033[0m\n' "$*"; eval "$@"; }
. hack/upgrade-demo/env.sh
CPS="upgrade-control-plane upgrade-control-plane2 upgrade-control-plane3"

say "Stop the API servers: the control plane goes quiet before the storage bank switch"
for n in $CPS; do docker exec $n sh -c 'mkdir -p /root/off && mv /etc/kubernetes/manifests/kube-apiserver.yaml /root/off/'; done
sleep 15
say "Power-cycle the chip on bank A"
stop_chip
cp $JDIR/nvm.journal $JDIR/bank-b.journal
cp $JDIR/bank-a.journal $JDIR/nvm.journal
start_chip logs/upgrade/chip-rollback.log
run "grep -E 'console|replayed' logs/upgrade/chip-rollback.log"
say "Put back the previous release's static pod manifests that kubeadm saved"
for n in $CPS; do
  docker exec $n sh -c 'd=$(ls -d /etc/kubernetes/tmp/kubeadm-backup-manifests-* | sort | head -1); cp $d/*.yaml /etc/kubernetes/manifests/'
done
sleep 60
run "$K get --raw /version | grep gitVersion"
run "$K get nodes"
run "$K get deploy web"
