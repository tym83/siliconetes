#!/usr/bin/env bash
# Runs tb_ose_top on the RTL with Verilator (NSUB=8, KEYW=8).
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
obj="${OBJ:-$here/obj_dir}"
cd "$here"
verilator --binary --timing -Wno-fatal -Wno-WIDTH -Wno-UNUSEDSIGNAL \
  --top-module tb_ose_top -Mdir "$obj" tb_ose_top.sv ../../rtl/ose/ose_top.sv >/dev/null
"$obj/Vtb_ose_top"
# ring occupancy: 8-entry ring fills up and compaction frees it
verilator --binary --timing -Wno-fatal -Wno-WIDTH -Wno-UNUSEDSIGNAL +define+RING_TEST \
  --top-module tb_ose_top -Mdir "$obj-ring" tb_ose_top.sv ../../rtl/ose/ose_top.sv >/dev/null
"$obj-ring/Vtb_ose_top"
