#!/usr/bin/env bash
# Records demo.sh with asciinema and renders it to a GIF with agg:
#   record.sh <out-prefix>   writes <out-prefix>.cast and <out-prefix>.gif
set -euo pipefail
. "$(dirname "$0")/env.sh"
out=$1
AGG=${AGG:-$HOME/qks-tools/agg}
export PAUSE=${PAUSE:-2}
asciinema rec --overwrite -q --cols 132 --rows 40 -c "$(dirname "$0")/demo.sh" "$out.cast"
"$AGG" --font-size 14 --idle-time-limit 3 "$out.cast" "$out.gif"
ls -la "$out.cast" "$out.gif"
