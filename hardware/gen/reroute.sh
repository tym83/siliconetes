#!/bin/sh
# usage: reroute.sh <board>  - after a pin swap in gen/boards.py: update pad nets of the routed board from the
# new schematic, let Freerouting finish the changed nets on top of the existing copper, clean up, run DRC.
B=$1
cd /work/hw/$B || exit 1
kicad-cli sch export netlist -o $B.net $B.kicad_sch >/dev/null
cd /work/gen && python3 repin.py /work/hw/$B/$B.kicad_pcb /work/hw/$B/$B.net 2>&1 | grep -v -i -E 'warn|swig'
cd /work/hw/$B
python3 -c "import pcbnew as p; b=p.LoadBoard('$B.kicad_pcb'); p.ExportSpecctraDSN(b,'$B.dsn')"
/work/tools/freerouting-cli -de $B.dsn -do $B.ses -mp 40 --router.optimizer.enabled=false --router.autorouter.fallback_strategies=false > freerouting-reroute.log 2>&1 || true
tail -2 freerouting-reroute.log
python3 /work/gen/post.py $B.kicad_pcb $B.ses $B.json 2>&1 | grep -v -i -E 'warn|swig'
for i in 1 2 3; do python3 /work/gen/dangling.py $B.kicad_pcb 2>&1 | grep -v -i -E 'warn|swig'; done
kicad-cli pcb drc --severity-all --schematic-parity -o drc.rpt $B.kicad_pcb | tail -1
grep '^\[' drc.rpt | sed 's/:.*//' | sort | uniq -c | sort -rn
