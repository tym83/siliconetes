"""Write schematic, project files and the PCB input JSON for every board into OUT/<board>/."""
import json, os, sys
import boards
from layouts import LAYOUTS

OUT = sys.argv[1] if len(sys.argv) > 1 else 'out'
only = sys.argv[2:]

RULES = {"min_clearance": 0.1, "min_connection": 0.0, "min_copper_edge_clearance": 0.3, "min_hole_clearance": 0.2,
         "min_hole_to_hole": 0.25, "min_microvia_diameter": 0.2, "min_microvia_drill": 0.1, "min_resolved_spokes": 1,
         "min_silk_clearance": 0.0, "min_text_height": 0.5, "min_text_thickness": 0.08, "min_through_hole_diameter": 0.2,
         "min_track_width": 0.1, "min_via_annular_width": 0.1, "min_via_diameter": 0.4,
         "solder_mask_to_copper_clearance": 0.0, "use_height_for_length_calcs": True}


def netclass(name, clr, tw, vd, vdr, prio):
    return {"name": name, "clearance": clr, "track_width": tw, "via_diameter": vd, "via_drill": vdr,
            "diff_pair_width": 0.127, "diff_pair_gap": 0.15, "diff_pair_via_gap": 0.25, "microvia_diameter": 0.3,
            "microvia_drill": 0.1, "wire_width": 6, "bus_width": 12, "line_style": 0,
            "schematic_color": "rgba(0, 0, 0, 0.000)", "pcb_color": "rgba(0, 0, 0, 0.000)", "priority": prio}


PRO = {"board": {"design_settings": {"rules": RULES, "defaults": {}}}, "meta": {"filename": "", "version": 3},
       "schematic": {"legacy_lib_dir": "", "legacy_lib_list": []}, "sheets": [], "text_variables": {}}

for name, fn in boards.ALL.items():
    if only and name not in only:
        continue
    bd = fn()
    d = os.path.join(OUT, name)
    os.makedirs(d, exist_ok=True)
    flags = bd.write_sch(os.path.join(d, name + '.kicad_sch'))
    bd.to_json(os.path.join(d, name + '.json'), LAYOUTS[name])
    pro = json.loads(json.dumps(PRO))
    pro['meta']['filename'] = name + '.kicad_pro'
    lay = LAYOUTS[name]
    pro['net_settings'] = {"classes": [netclass('Default', 0.1, 0.127, 0.45, 0.2, 2147483647),
                                       netclass('PWR', 0.15, lay.get('pwr_width', 0.5), 0.6, 0.3, 0)],
                           "meta": {"version": 4}, "net_colors": None, "netclass_assignments": None,
                           "netclass_patterns": [{"netclass": "PWR", "pattern": '/' + n} for n in lay.get('pwr_nets', [])]}
    with open(os.path.join(d, name + '.kicad_pro'), 'w') as f:
        json.dump(pro, f, indent=2)
    with open(os.path.join(d, 'fp-lib-table'), 'w') as f:
        f.write('(fp_lib_table\n  (version 7)\n  (lib (name "ks_pcie")(type "KiCad")(uri "${KIPRJMOD}/../lib/ks_pcie.pretty")'
                '(options "")(descr "PCIe x1 slot footprint converted from LCSC C598487"))\n)\n')
    io = dict(bd.meta.get('io', {}))
    with open(os.path.join(d, name + '.lpf'), 'w') as f:
        f.write('# ECP5 pin constraints for %s, generated from the board description (hardware/gen).\n' % name)
        f.write('# SPI boot flash uses the dedicated configuration balls: CCLK U3 (via USRMCLK), CSSPIN R2,\n'
                '# MOSI W2, MISO V2, WP Y2, HOLD W1.\n')
        f.write('SYSCONFIG CONFIG_IOVOLTAGE=3.3 COMPRESS_CONFIG=ON MCCLK_FREQ=62 SLAVE_SPI_PORT=DISABLE MASTER_SPI_PORT=ENABLE;\n')
        for net in sorted(io):
            ball = io[net]
            if net.startswith(('PCIE_HTX', 'PCIE_HRX', 'REFCLK100')):
                continue
            port = net.replace('+', '')
            f.write('LOCATE COMP "%s" SITE "%s";\n' % (port, ball))
            f.write('IOBUF PORT "%s" IO_TYPE=LVCMOS33;\n' % port)
        for clk in ('CLK25', 'X_REFCLK', 'X_H2C_CLK', 'ETH_RXC', 'S0_C2H_CLK', 'S1_C2H_CLK'):
            if clk in io:
                f.write('FREQUENCY PORT "%s" %d MHZ;\n' % (clk, 125 if clk == 'ETH_RXC' else 25 if clk == 'CLK25' else 100))
    print(name, len(bd.parts), 'parts', len(bd.nets()), 'nets', 'pwr flags:', flags)
