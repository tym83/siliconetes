#!/usr/bin/env python3
"""Print the headline numbers of a LibreLane final/metrics.json."""
import json, sys
m = json.load(open(sys.argv[1]))
def g(*keys):
    for k in keys:
        if k in m:
            return m[k]
    return "n/a"
out = {
    "die_area_um2": g("design__die__area"),
    "core_area_um2": g("design__core__area"),
    "utilization": g("design__instance__utilization"),
    "std_cells": g("design__instance__count__stdcell", "design__instance__count"),
    "power_total_W": g("power__total"),
    "setup_ws_tt_ns": g("timing__setup__ws__corner:nom_tt_025C_1v80"),
    "setup_ws_ss_ns": g("timing__setup__ws__corner:nom_ss_100C_1v60"),
    "setup_ws_all_corners_ns": g("timing__setup__ws"),
    "tns_setup_ns": g("timing__setup__tns"),
    "hold_ws_all_corners_ns": g("timing__hold__ws"),
    "wire_length_um": g("route__wirelength"),
    "magic_drc_errors": g("magic__drc_error__count"),
    "klayout_drc_errors": g("klayout__drc_error__count"),
    "lvs_errors": g("design__lvs_error__count"),
    "antenna_violations": g("route__antenna_violation__count"),
}
print(" ".join(f"{k}={v}" for k, v in out.items()))
