"""ECP5 caBGA381 block: power/config pins by symbol pin name, user I/O allocated from the ball list that all
densities (25F/45F/85F) share, taken from the Project Trellis database (prjtrellis-db iodb.json)."""
import json, os
import libs

DB = json.load(open(os.path.join(os.path.dirname(__file__), 'data', 'ecp5_cabga381_io.json')))
COMMON = set(DB['LFE5U-25F']) & set(DB['LFE5U-45F']) & set(DB['LFE5U-85F'])


class Planner:
    def __init__(self, device='LFE5U-25F'):
        self.io = {b: v for b, v in DB[device].items() if b in COMMON or device.startswith('LFE5UM5G')}
        self.used = {}

    def take(self, net, banks, pclk=False, ball=None):
        if ball:
            assert ball in self.io and ball not in self.used, (net, ball)
            self.used[ball] = net
            return ball
        for bank in banks:
            cands = sorted(b for b, v in self.io.items() if v['bank'] == bank and b not in self.used)
            if pclk:
                cands = [b for b in cands if self.io[b]['fn'].startswith('PCLKT')]
            # keep dedicated configuration balls of bank 8 for explicit use
            cands = [b for b in cands if bank != 8]
            if cands:
                self.used[cands[0]] = net
                return cands[0]
        raise RuntimeError('no ball for %s in banks %s' % (net, banks))

    def group(self, nets, banks):
        return {self.take(n, banks): n for n in nets}


def fpga(bd, value, symbol, device, io_map, vcc='+1V1', vccio='+3V3', vccaux='+2V5', serdes=None,
         group='FPGA', extra=None, lcsc='', mpn=None, dk=''):
    """Place the FPGA with power, configuration and the given user-I/O map {ball: net}."""
    pins = {}
    for p in libs.pins(symbol):
        n, nm = p['num'], p['name']
        if nm == 'GND':
            pins[n] = 'GND'
        elif nm == 'VCC':
            pins[n] = vcc
        elif nm in ('VCCAUX',) or nm.startswith('VCCAUXA'):
            pins[n] = vccaux
        elif nm.startswith('VCCIO'):
            pins[n] = vccio
        elif serdes and (nm.startswith('VCCA') or nm.startswith('VCCH')):
            pins[n] = serdes
    cfg = {'CFG_0': 'FPGA_CFG0', 'CFG_1': 'FPGA_CFG1', 'CFG_2': 'FPGA_CFG2', 'TDI': 'JTAG_TDI', 'TDO': 'JTAG_TDO',
           'TCK': 'JTAG_TCK', 'TMS': 'JTAG_TMS', 'CCLK': 'FLASH_CLK', '~{INIT}': 'FPGA_INITN',
           '~{PROGRAM}': 'FPGA_PROGRAMN', 'DONE': 'FPGA_DONE'}
    for p in libs.pins(symbol):
        if p['name'] in cfg:
            pins[p['num']] = cfg[p['name']]
    # SPI flash (bank 8 dual-purpose balls)
    pins.update({'R2': 'FLASH_CS_N', 'W2': 'FLASH_MOSI', 'V2': 'FLASH_MISO', 'Y2': 'FLASH_WP_N', 'W1': 'FLASH_HOLD_N'})
    pins.update(io_map)
    if extra:
        pins.update(extra)
    return bd.add('U', symbol, 'Package_BGA:Lattice_caBGA-381_17x17mm_Layout20x20_P0.8mm', value, pins, group,
                  MPN=mpn or value, Manufacturer='Lattice Semiconductor', LCSC=lcsc, DigiKey=dk,
                  Assembly='reflow only (BGA 0.8 mm, X-ray inspection recommended)')
