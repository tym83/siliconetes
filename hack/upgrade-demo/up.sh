#!/usr/bin/env bash
# In the stand guest: powers on a second emulated chip and creates the HA cluster "upgrade" at $FROM on it.
set -u
cd "$(dirname "$0")/../.."
. hack/upgrade-demo/env.sh
mkdir -p $JDIR logs/upgrade
kind delete cluster --name upgrade >/dev/null 2>&1
stop_chip
rm -f $JDIR/nvm.journal
start_chip logs/upgrade/chip.log
grep -E "console:|boot:" logs/upgrade/chip.log | sed -E 's/^time="[^"]*" //'
gw=$(docker network inspect kind -f '{{range .IPAM.Config}}{{.Gateway}} {{end}}' | tr ' ' '\n' | grep -E '^[0-9]+\.' | head -1)
sed "s/CHIP_ADDR:2379/$gw:$CHIP_PORT/" hack/upgrade-demo/kind-ha.yaml > /tmp/kind-upgrade.yaml
kind create cluster --config /tmp/kind-upgrade.yaml --image kindest/node:$FROM --retain --wait 5m > logs/upgrade/kind-create.log 2>&1
echo "kind exit=$?"
kubectl --context kind-upgrade get nodes -o wide
