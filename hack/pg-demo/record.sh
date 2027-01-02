#!/usr/bin/env bash
# Stand guest: records the demo as $WORK/pgcard-demo.cast. Convert it to a GIF
# with agg on the workstation: agg --font-size 14 pgcard-demo.cast pgcard-demo.gif
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
. "$here/env.sh"
mkdir -p "$WORK"
TERM=xterm-256color PAUSE=${PAUSE:-2} asciinema rec --overwrite -q --cols 150 --rows 42 \
  -t "siliconetes: the PostgreSQL card" -c "$here/run.sh" "$WORK/pgcard-demo.cast"
