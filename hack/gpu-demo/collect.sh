#!/usr/bin/env bash
# Stand guest: copies the devd and trace logs next to each other and computes the timing report.
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
. "$here/env.sh"
docker cp "$NODE":/var/log/siliconetes-devd.log "$WORK/devd.log"
docker cp "$NODE":/var/log/siliconetes-devd.out "$WORK/devd.out"
"$DEVD_BIN" timing "$WORK/devd.log" "$WORK/trace.log" > "$WORK/timing.txt"
cat "$WORK/timing.txt"
