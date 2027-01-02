"""Board outlines, stackups and placement regions (mm, origin top-left, y down)."""


def ring(cx, cy, half=9.6, depth=4.5, gap=0.4):
    """Four rectangles around a BGA centred at (cx, cy) for bottom-side decoupling."""
    a = half + gap
    return [[cx - a, cy - a - depth, 2 * a, depth], [cx - a, cy + a, 2 * a, depth],
            [cx - a - depth - 0.6, cy - a, depth + 0.6, 2 * a], [cx + a, cy - a, depth + 0.6, 2 * a]]


def shift(rects, dy):
    return [[x, y + dy, w, h] for x, y, w, h in rects]


def card(fpga_ref, top=0, band=None, band_fixed=None, pwr=None, vcc='+1V1', W=70, H=75):
    """Card outline: an optional I/O band of height `top` along the top edge, then the common card area."""
    fx, fy = 35, 33 + top
    g = {
        'FPGA_DEC': {'rects': ring(fx, fy), 'side': 'B', 'force_side': True},
        'SDRAM': {'rects': shift([[51, 13, 18.5, 46]], top)},
        'POWER': {'rects': shift([[9, 1, 38, 15]], top)},
        'TEST': {'rects': shift([[48, 1, 13.5, 11]], top)},
        'FLASH': {'rects': shift([[1, 17, 17.5, 27]], top)},
        'FPGA_CFG': {'rects': shift([[1, 45, 22, 27]], top)},
        'EDGE': {'rects': shift([[24, 48.5, 26, 9]], top)},
        'UI': {'rects': shift([[51, 60, 18.5, 12]], top)},
    }
    if band:
        g.update(band)
    Ht = H + top
    fixed = {'H1': [4, 4 + top, 0, 'F'], 'H2': [W - 4, 4 + top, 0, 'F'], 'J1': [W / 2, Ht + 5, 0, 'F'],
             fpga_ref: [fx, fy, 0, 'F']}
    if band_fixed:
        fixed.update(band_fixed)
    return dict(w=W, h=Ht, layers=6, edge_tab=[W / 2 - 12.625, W / 2 + 12.625], groups=g, fixed=fixed,
                spill=shift([[24, 58, 26, 14]], top),
                planes=[{'layer': 'In1.Cu', 'net': 'GND'}, {'layer': 'In4.Cu', 'net': '+3V3'},
                        {'layer': 'In3.Cu', 'net': vcc, 'rect': [fx - 10, 8 + top, fx + 10, fy + 10]}],
                pwr_nets=pwr or ['SW_1V1'])


MAIN = dict(
    w=150, h=115, layers=6,
    fixed={'U1': [72, 70, 0, 'F'], 'J5': [48, 12, 0, 'F'], 'J6': [48, 31, 0, 'F'], 'J4': [137, 14, 90, 'F'],
           'J2': [26.5, 70, 180, 'F'], 'J3': [22, 111, 0, 'F'], 'BT1': [129, 104, 0, 'F'],
           'H1': [4, 4, 0, 'F'], 'H2': [146, 4, 0, 'F'], 'H3': [4, 111, 0, 'F'], 'H4': [146, 111, 0, 'F']},
    groups={
        'FPGA_DEC': {'rects': ring(72, 70), 'side': 'B', 'force_side': True},
        'SDRAM': {'rects': [[88, 46, 48, 44]]},
        'FLASH': {'rects': [[45, 86, 22, 11]]},
        'FPGA_CFG': {'rects': [[45, 97, 50, 16]]},
        'ETH': {'rects': [[36, 38, 20.5, 16.5], [3, 76, 53, 11.5]]},
        'CONSOLE': {'rects': [[3, 88, 38, 14]]},
        'RTC': {'rects': [[97, 92, 20, 21]]},
        'POWER': {'rects': [[95, 3, 37, 39]]},
        'SLOT0': {'rects': [[66, 2, 27, 15]]},
        'SLOT1': {'rects': [[66, 19, 27, 15]]},
        'UI': {'rects': [[9, 2, 22, 12]]},
        'TEST': {'rects': [[9, 16, 22, 20]]},
    },
    spill=[[137, 46, 11, 44]],
    planes=[{'layer': 'In1.Cu', 'net': 'GND'}, {'layer': 'In4.Cu', 'net': '+3V3'},
            {'layer': 'In3.Cu', 'net': '+1V1', 'rect': [62, 20, 96, 80]}],
    pwr_nets=['+12V', 'VIN_RAW', 'VIN_F', 'SW_3V3', 'SW_3V3S', 'SW_1V1', '+3V3_SLOT'])

LAYOUTS = {
    'ks-main': MAIN,
    'ks-card': card('U2'),
    'ks-card-net': card('U2', top=36, band={'ETH': {'rects': [[38.5, 1, 30.5, 34], [1, 9, 15.5, 26]]}},
                        band_fixed={'J3': [22, 27, 90, 'F']}),
    'ks-card-nvm': card('U2', top=18, band={'NVM': {'rects': [[20, 1, 49, 16]]}},
                        band_fixed={'J3': [10, 8, 180, 'F']}),
    'ks-card-pcie': card('U2', top=22, vcc='+1V2', pwr=['SW_1V2', '+12V'],
                         band={'PCIE': {'rects': [[37, 1, 32, 20], [1, 12, 34, 9]]}},
                         band_fixed={'J3': [18, 5, 0, 'F']}),
}
