#!/usr/bin/env bash
# Builds everything the kube-silicon VM runs, in the stand guest: the boot ROM firmware, the
# Verilated models the unit and card servers link, the servers and the card firmware processes.
set -euo pipefail
. "$(dirname "$0")/env.sh"
cd "$KS_ROOT"
export PATH=/usr/local/go/bin:$PATH
export GOFLAGS=${GOFLAGS:--p=2}
J=${J:-6}
nice make -C qemu/firmware -s
for e in boot chip dev netcard gitops pgcard; do nice make -C emu/$e -s -j"$J" >/dev/null; done
mkdir -p "$KS_BIN"
for c in ks-image ks-vfu-boot ks-vfu-ose ks-vfu-gpu ks-vfu-gitops ks-vfu-pg siliconetes-gitops siliconetes-pgcard; do
  if [ -f cmd/$c/go.mod ]; then (cd cmd/$c && nice go build -o "$KS_BIN/$c" .); else nice go build -o "$KS_BIN/$c" ./cmd/$c; fi
done
# the network card runs inside a privileged container with the pod network namespaces (as in
# hack/netcard-demo/localtest.sh), whose libc differs from the guest's: static binaries
static=(-tags netgo,osusergo -ldflags '-s -w -linkmode external -extldflags "-static"')
(cd cmd/siliconetes-netcard && CGO_ENABLED=1 nice go build "${static[@]}" -o "$KS_BIN/siliconetes-netcard" .)
CGO_ENABLED=1 nice go build "${static[@]}" -o "$KS_BIN/ks-vfu-net" ./cmd/ks-vfu-net
nice go build -o "$KS_BIN/smoke" ./hack/smoke
nice go build -o "$KS_BIN/ectl" ./hack/ectl
CGO_ENABLED=0 nice go build -o "$KS_BIN/netcard-echo" ./hack/netcard-demo/echo
ls "$KS_BIN"
