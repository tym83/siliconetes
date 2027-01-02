#!/usr/bin/env bash
# Builds the Verilated slot library (emu/dev) and a static siliconetes-devd binary at bin/siliconetes-devd.
# The binary is static so it runs inside a kind node container, whose libc differs from the host's.
set -euo pipefail
root="$(cd "$(dirname "$0")/../.." && pwd)"
make -C "$root/emu/dev" >/dev/null
mkdir -p "$root/bin"
cd "$root/cmd/siliconetes-devd"
CGO_ENABLED=1 go build -tags netgo,osusergo -ldflags '-s -w -linkmode external -extldflags "-static"' \
  -o "$root/bin/siliconetes-devd" .
echo "built $root/bin/siliconetes-devd"
