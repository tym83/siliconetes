#!/usr/bin/env bash
# Brings up the conformance stand on the stand VM: builds the chip, starts it, creates kind.
# Usage: hack/stand/up.sh [k8s-version]
set -euo pipefail
ver="${1:-v1.38.0}"
root="$(cd "$(dirname "$0")/../.." && pwd)"
cd "$root"
make -C emu/chip >/dev/null && make -C emu/boot >/dev/null
export GOFLAGS=-mod=mod PATH=$PATH:/usr/local/go/bin
go build -o bin/siliconetes ./cmd/siliconetes
docker network inspect kind >/dev/null 2>&1 || docker network create kind >/dev/null
gw=$(docker network inspect kind -f '{{range .IPAM.Config}}{{.Gateway}} {{end}}' | tr ' ' '\n' | grep -E '^[0-9]+\.' | head -1)
mkdir -p /var/tmp/siliconetes logs
if ! pgrep -f bin/siliconetes >/dev/null; then
  nohup bin/siliconetes --listen "$gw:2379" --debug-listen 0.0.0.0:8080 \
    --journal /var/tmp/siliconetes/nvm.journal > logs/siliconetes.log 2>&1 &
  sleep 2
fi
sed "s/CHIP_ADDR/$gw/" hack/stand/kind-silicon.yaml > /tmp/kind-silicon.yaml
image="kindest/node:$ver"
docker image inspect "$image" >/dev/null 2>&1 || docker pull "$image" || kind build node-image --type release "$ver" --image "$image"
kind create cluster --config /tmp/kind-silicon.yaml --image "$image" --wait 5m
kubectl --context kind-silicon get nodes -o wide
