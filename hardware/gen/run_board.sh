#!/bin/sh
# usage: run_board.sh <board> [passes]
# Runs inside the kicad/kicad:10.0.9-full container with this layout: /work/gen = hardware/gen,
# /work/hw/<board> = output of `python3 make.py` for the board plus /work/hw/lib = hardware/lib,
# /work/tools/freerouting-cli = Freerouting CLI 2.6.0 (native build).
set -e
B=$1; P=${2:-40}
cd /work/hw/$B
kicad-cli sch export netlist -o $B.net $B.kicad_sch >/dev/null
python3 /work/gen/pcb.py $B.json $B.kicad_pcb 2>&1 | grep -v -i warn
python3 -c "import pcbnew as p; b=p.LoadBoard('$B.kicad_pcb'); p.ExportSpecctraDSN(b,'$B.dsn')"
/work/tools/freerouting-cli -de $B.dsn -do $B.ses -mp $P --router.optimizer.enabled=false $FR_EXTRA > freerouting.log 2>&1 || true
tail -3 freerouting.log
python3 /work/gen/post.py $B.kicad_pcb $B.ses $B.json 2>&1 | grep -v -i -E 'warn|swig'
for i in 1 2 3 4; do python3 /work/gen/dangling.py $B.kicad_pcb 2>&1 | grep -v -i -E 'warn|swig'; done
kicad-cli pcb drc --severity-all --schematic-parity -o drc.rpt $B.kicad_pcb | tail -1
grep '^\[' drc.rpt | sed 's/:.*//' | sort | uniq -c | sort -rn
