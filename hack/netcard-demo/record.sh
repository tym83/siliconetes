#!/usr/bin/env bash
# Stand guest: records the demo as an asciinema cast ($WORK/netcard-demo.cast). Convert it to a GIF
# with agg on the workstation: agg --font-size 14 netcard-demo.cast netcard-demo.gif
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
. "$here/env.sh"
mkdir -p "$WORK"
TERM=xterm-256color PAUSE=${PAUSE:-2} asciinema rec --overwrite -q --cols 150 --rows 42 \
  -t "siliconetes: the cluster network card enforces NetworkPolicy" -c "$here/run.sh" "$WORK/netcard-demo.cast"
