#!/usr/bin/env bash
# Builds the Verilated network card library (emu/netcard) and a static siliconetes-netcard binary
# at bin/siliconetes-netcard. The binary is static so it runs inside a kind node container, whose
# libc differs from the host's.
set -euo pipefail
root="$(cd "$(dirname "$0")/../.." && pwd)"
make -C "$root/emu/netcard" >/dev/null
mkdir -p "$root/bin"
cd "$root/cmd/siliconetes-netcard"
CGO_ENABLED=1 go build -tags netgo,osusergo -ldflags '-s -w -linkmode external -extldflags "-static"' \
  -o "$root/bin/siliconetes-netcard" .
cd "$root"
CGO_ENABLED=0 go build -o "$root/bin/netcard-echo" ./hack/netcard-demo/echo
echo "built $root/bin/siliconetes-netcard $root/bin/netcard-echo"
