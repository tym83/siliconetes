#!/bin/sh
# Run the SPICE decks with ngspice and the sky130 device models, then plot.
# Needs ngspice, python3 with numpy and matplotlib, and the sky130A PDK under $PDK_ROOT.
set -e
HERE=$(cd "$(dirname "$0")" && pwd); ROOT=$(cd "$HERE/../.." && pwd)
PDK_ROOT=${PDK_ROOT:-/work/pdk}
LOG=$ROOT/logs/eda/spice; IMG=$ROOT/docs/img/eda; RUN=${SPICE_RUN:-/work/spice}
mkdir -p "$LOG" "$IMG" "$RUN"
cp "$HERE"/*.sp "$RUN"/
cd "$RUN"
echo ".lib $PDK_ROOT/sky130A/libs.tech/ngspice/sky130.lib.spice tt" > sky130_lib.spice
cp "$PDK_ROOT/sky130A/libs.ref/sky130_fd_sc_hd/spice/sky130_fd_sc_hd.spice" .
printf 'set ngbehavior=hsa\nset ng_nomodcheck\nset num_threads=4\n' > .spiceinit
for d in $(cd "$HERE" && ls *.sp); do
  n=$(basename "$d" .sp)
  ngspice -b "$d" > "$LOG/$n.log" 2>&1 || { echo "$n failed"; tail -20 "$LOG/$n.log"; exit 1; }
done
python3 "$HERE/plot.py" "$RUN" "$IMG" | tee "$LOG/snm.log"
for n in sram6t xnor_eq8 stdcell; do grep -hE "^(t_|q_after|q_hold|i_hold|d_eq|e_[0-9]|nand2_|dff_)" "$LOG/$n.log"; done | tee "$LOG/summary.txt"
