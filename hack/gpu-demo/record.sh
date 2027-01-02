#!/usr/bin/env bash
# Stand guest: records the demo as an asciinema cast ($WORK/gpu-demo.cast). Convert it to a GIF with agg
# on the workstation: agg --font-size 14 gpu-demo.cast gpu-demo.gif
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
. "$here/env.sh"
TERM=xterm-256color PAUSE=${PAUSE:-2} asciinema rec --overwrite -q --cols 150 --rows 42 \
  -t "siliconetes: GPU hot-plug through DRA" -c "$here/run.sh" "$WORK/gpu-demo.cast"
