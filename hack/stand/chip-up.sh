#!/usr/bin/env bash
# In the stand guest: power-cycles the emulated chip with an empty NVM journal and creates the kind cluster on it.
set -u
cd ~/siliconetes
kind delete cluster --name silicon >/dev/null 2>&1
pkill -x siliconetes; sleep 1
# a fresh object store: empty NVM journal
# the fuses (nvm.journal.otp) stay: a rebuilt firmware is signed with nvm.journal.key and boots on the same machine
rm -f /var/lib/siliconetes/nvm.journal
# fuses written by the firmware before signed boot (a bare digest) belong to an older machine
grep -qs '^lms-' /var/lib/siliconetes/nvm.journal.otp || rm -f /var/lib/siliconetes/nvm.journal.otp
setsid nohup bin/siliconetes --listen 0.0.0.0:2379 --debug-listen 0.0.0.0:8080 \
  --journal /var/lib/siliconetes/nvm.journal > logs/siliconetes.log 2>&1 < /dev/null &
sleep 2
gw=$(docker network inspect kind -f '{{range .IPAM.Config}}{{.Gateway}} {{end}}' | tr ' ' '\n' | grep -E '^[0-9]+\.' | head -1)
sed "s/CHIP_ADDR/$gw/" hack/stand/kind-silicon.yaml > /tmp/kind-silicon.yaml
kind create cluster --config /tmp/kind-silicon.yaml --image kindest/node:v1.38.0 --retain --wait 5m > logs/kind-create.log 2>&1
echo "kind exit=$?"
tail -3 logs/kind-create.log
kubectl get nodes -o wide
