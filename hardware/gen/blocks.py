"""Reusable circuit blocks. Every block takes the board and the nets it connects to."""

HAND = 'hand'
FINE = 'hand (fine tip)'
REFLOW = 'reflow only'


def decouple(bd, net, n100, n10, group, side='F', n22=0):
    for _ in range(n100):
        bd.C('100n', net, 'GND', group, side)
    for _ in range(n10):
        bd.C('10u', net, 'GND', group, side, size='0603', MPN='generic 0603 10uF 10V X5R')
    for _ in range(n22):
        bd.C('22u', net, 'GND', group, side, size='0805', MPN='generic 0805 22uF 10V X5R')


def fpga_support(bd, group='FPGA_CFG', vcc='+1V1'):
    # SPI master boot: CFG[2:0] = 010 (ECP5 sysCONFIG, TN1260)
    bd.R('4k7', 'FPGA_CFG0', 'GND', group)
    bd.R('4k7', 'FPGA_CFG1', '+3V3', group)
    bd.R('4k7', 'FPGA_CFG2', 'GND', group)
    bd.R('10k', 'FPGA_PROGRAMN', '+3V3', group)
    bd.R('10k', 'FPGA_INITN', '+3V3', group)
    bd.R('10k', 'FPGA_DONE', '+3V3', group)
    bd.R('4k7', 'JTAG_TCK', 'GND', group)
    bd.add('SW', 'Switch:SW_Push', 'Button_Switch_SMD:SW_SPST_B3U-1000P', 'PROGRAMN', {'1': 'FPGA_PROGRAMN', '2': 'GND'},
           group, MPN='B3U-1000P', Manufacturer='Omron', LCSC='C231329', Assembly=HAND)
    decouple(bd, vcc, 8, 2, 'FPGA_DEC', side='B')
    decouple(bd, '+2V5', 2, 1, 'FPGA_DEC', side='B')
    decouple(bd, '+3V3', 7, 2, 'FPGA_DEC', side='B')


def flash(bd, group='FLASH', prefix='FLASH', lcsc='C97521'):
    bd.add('U', 'Memory_Flash:W25Q128JVS', 'Package_SO:SOIC-8_5.3x5.3mm_P1.27mm', 'W25Q128JVSIQ',
           {'1': prefix + '_CS_N', '2': prefix + '_MISO', '3': prefix + '_WP_N', '4': 'GND', '5': prefix + '_MOSI',
            '6': prefix + '_CLK', '7': prefix + '_HOLD_N', '8': '+3V3'}, group,
           MPN='W25Q128JVSIQ', Manufacturer='Winbond', LCSC=lcsc, DigiKey='W25Q128JVSIQ-ND', Assembly=HAND)
    bd.R('10k', prefix + '_CS_N', '+3V3', group)
    bd.R('10k', prefix + '_WP_N', '+3V3', group)
    bd.R('10k', prefix + '_HOLD_N', '+3V3', group)
    bd.C('100n', '+3V3', 'GND', group)


SDRAM_PINS = {'23': 'A0', '24': 'A1', '25': 'A2', '26': 'A3', '29': 'A4', '30': 'A5', '31': 'A6', '32': 'A7', '33': 'A8',
              '34': 'A9', '22': 'A10', '35': 'A11', '36': 'A12', '20': 'BA0', '21': 'BA1', '16': 'WE_N', '17': 'CAS_N',
              '18': 'RAS_N', '19': 'CS_N', '37': 'CKE', '38': 'CLK', '15': 'DQML', '39': 'DQMH'}
DQ_PINS = ['2', '4', '5', '7', '8', '10', '11', '13', '42', '44', '45', '47', '48', '50', '51', '53']


def sdram(bd, idx, group, shared='SD_', dq_base=0):
    """One 16M x 16 SDR SDRAM. Address/command is shared (SD_A0...), data nets are SD_DQ<n>."""
    pins = {}
    for n, s in SDRAM_PINS.items():
        if s == 'DQML':
            pins[n] = '%sDQM%d' % (shared, dq_base // 8)
        elif s == 'DQMH':
            pins[n] = '%sDQM%d' % (shared, dq_base // 8 + 1)
        elif s == 'CLK':
            pins[n] = '%sCLK%d' % (shared, idx)
        else:
            pins[n] = shared + s
    for i, n in enumerate(DQ_PINS):
        pins[n] = '%sDQ%d' % (shared, dq_base + i)
    for n in ('1', '14', '27', '3', '9', '43', '49'):
        pins[n] = '+3V3'
    for n in ('28', '41', '54', '6', '12', '46', '52'):
        pins[n] = 'GND'
    bd.add('U', 'Memory_RAM:MT48LC16M16A2TG', 'Package_SO:TSOP-II-54_22.2x10.16mm_P0.8mm', 'W9825G6KH-6', pins, group,
           MPN='W9825G6KH-6', Manufacturer='Winbond', LCSC='C62246', DigiKey='W9825G6KH-6-ND',
           Note='JEDEC 54-TSOP-II 16Mx16 SDRAM, pin-compatible with the MT48LC16M16A2TG symbol',
           Assembly=FINE + ' (TSOP 0.8 mm)')
    decouple(bd, '+3V3', 4, 1, group)


def sdram_nets(shared, nchips, width):
    nets = [shared + x for x in ('A0 A1 A2 A3 A4 A5 A6 A7 A8 A9 A10 A11 A12 BA0 BA1 WE_N CAS_N RAS_N CS_N CKE').split()]
    nets += ['%sCLK%d_R' % (shared, i) for i in range(nchips)]
    nets += ['%sDQM%d' % (shared, i) for i in range(width // 8)]
    nets += ['%sDQ%d' % (shared, i) for i in range(width)]
    return nets


def sdram_clk_series(bd, shared, nchips, group):
    for i in range(nchips):
        bd.R('22', '%sCLK%d_R' % (shared, i), '%sCLK%d' % (shared, i), group)


def osc(bd, net, group, freq='25MHz', lcsc='C669088', mpn='OT322525MJBA4SL'):
    bd.add('X', 'Oscillator:ASE-xxxMHz', 'Oscillator:Oscillator_SMD_Abracon_ASE-4Pin_3.2x2.5mm', freq + ' 3.3V',
           {'1': '+3V3', '2': 'GND', '3': net, '4': '+3V3'}, group, MPN=mpn, Manufacturer='YXC', LCSC=lcsc,
           Note='3225 4-pin CMOS oscillator, Abracon ASE footprint-compatible', Assembly=FINE)
    bd.C('100n', '+3V3', 'GND', group)


def leds(bd, nets, group, color='green'):
    for i, n in enumerate(nets):
        a = n + '_A'
        bd.R('1k', n, a, group)
        bd.add('D', 'Device:LED', 'LED_SMD:LED_0603_1608Metric', color, {'2': a, '1': 'GND'}, group,
               MPN='KT-0603G', Manufacturer='Hubei KENTO', LCSC='C12624', Assembly=HAND)


def power_led(bd, net, group):
    bd.R('2k2', net, 'PWR_LED_A', group)
    bd.add('D', 'Device:LED', 'LED_SMD:LED_0603_1608Metric', 'red', {'2': 'PWR_LED_A', '1': 'GND'}, group,
           MPN='KT-0603R', Manufacturer='Hubei KENTO', LCSC='C2286', Assembly=HAND)


def button(bd, net, group, label='USER'):
    bd.R('10k', net, '+3V3', group)
    bd.add('SW', 'Switch:SW_Push', 'Button_Switch_SMD:SW_SPST_B3U-1000P', label, {'1': net, '2': 'GND'}, group,
           MPN='B3U-1000P', Manufacturer='Omron', LCSC='C231329', Assembly=HAND)


def jtag_header(bd, group):
    bd.add('J', 'Connector_Generic:Conn_01x06', 'Connector_PinHeader_2.54mm:PinHeader_1x06_P2.54mm_Vertical', 'JTAG',
           {'1': '+3V3', '2': 'JTAG_TDO', '3': 'JTAG_TDI', '4': 'JTAG_TMS', '5': 'JTAG_TCK', '6': 'GND'}, group,
           MPN='PZ254V-11-06P', Manufacturer='XFCN', LCSC='C492405', Assembly=HAND,
           Note='pinout 1 VREF, 2 TDO, 3 TDI, 4 TMS, 5 TCK, 6 GND; use openFPGALoader with an FT232H/FT2232H cable')


def testpoints(bd, nets, group):
    for n in nets:
        bd.add('TP', 'Connector:TestPoint', 'TestPoint:TestPoint_Pad_D1.5mm', 'TP_' + n.lstrip('+'), {'1': n}, group,
               MPN='(copper pad)', Manufacturer='-', Assembly='-')


def mounting(bd, n, group='MECH'):
    for _ in range(n):
        bd.add('H', 'Mechanical:MountingHole', 'MountingHole:MountingHole_3.2mm_M3', 'M3', {}, group,
               MPN='(hole)', Manufacturer='-', Assembly='-')


def buck_3v3(bd, vin, vout, group, tag):
    """Diodes AP63203 fixed 3.3 V, 2 A synchronous buck (datasheet typical application)."""
    sw, bst = 'SW_' + tag, 'BST_' + tag
    bd.add('U', 'Regulator_Switching:AP63203WU', 'Package_TO_SOT_SMD:TSOT-23-6', 'AP63203WU-7',
           {'1': vout, '2': vin, '3': vin, '4': 'GND', '5': sw, '6': bst}, group,
           MPN='AP63203WU-7', Manufacturer='Diodes Inc.', LCSC='C780769', DigiKey='AP63203WU-7DICT-ND', Assembly=FINE)
    bd.C('100n', bst, sw, group)
    bd.add('L', 'Device:L', 'Inductor_SMD:L_Changjiang_FNR4030S', '4.7u', {'1': sw, '2': vout}, group,
           MPN='FNR4030S4R7MT', Manufacturer='Changjiang Microelectronics', LCSC='C167874', Assembly=HAND)
    bd.C('10u', vin, 'GND', group, size='1206', MPN='generic 1206 10uF 25V X5R')
    bd.C('100n', vin, 'GND', group)
    decouple(bd, vout, 0, 0, group, n22=2)


def buck_adj(bd, vin, vout, r_top, r_bot, group, tag):
    """TI TLV62569 2 A buck, Vout = 0.6 V * (1 + Rtop/Rbot)."""
    sw, fb = 'SW_' + tag, 'FB_' + tag
    bd.add('U', 'Regulator_Switching:TLV62569DBV', 'Package_TO_SOT_SMD:SOT-23-5', 'TLV62569DBVR',
           {'1': vin, '2': 'GND', '3': sw, '4': vin, '5': fb}, group,
           MPN='TLV62569DBVR', Manufacturer='Texas Instruments', LCSC='C141836', DigiKey='296-47722-1-ND', Assembly=FINE)
    bd.add('L', 'Device:L', 'Inductor_SMD:L_Changjiang_FNR4030S', '2.2u', {'1': sw, '2': vout}, group,
           MPN='FNR4030S2R2MT', Manufacturer='Changjiang Microelectronics', LCSC='C167869', Assembly=HAND)
    bd.R(r_top, vout, fb, group)
    bd.R(r_bot, fb, 'GND', group)
    bd.C('10u', vin, 'GND', group, size='0603', MPN='generic 0603 10uF 10V X5R')
    decouple(bd, vout, 0, 0, group, n22=2)


def ldo(bd, vin, vout, part, group, lcsc):
    bd.add('U', 'Regulator_Linear:' + part, 'Package_TO_SOT_SMD:SOT-23-5', part + 'TRG1',
           {'1': vin, '2': 'GND', '3': vin, '5': vout}, group,
           MPN=part + 'TRG1', Manufacturer='Diodes Inc.', LCSC=lcsc, Assembly=FINE)
    bd.C('1u', vin, 'GND', group)
    bd.C('1u', vout, 'GND', group)


def power_in_12v(bd, group):
    bd.add('J', 'Connector:Barrel_Jack', 'Connector_BarrelJack:BarrelJack_CUI_PJ-063AH_Horizontal', '12V 5.5/2.1',
           {'1': 'VIN_RAW', '2': 'GND'}, group, MPN='PJ-063AH', Manufacturer='Same Sky (CUI)', LCSC='C22434582', DigiKey='CP-063AH-ND',
           Assembly=HAND)
    bd.add('F', 'Device:Polyfuse', 'Fuse:Fuse_1812_4532Metric', '3A hold', {'1': 'VIN_RAW', '2': 'VIN_F'}, group,
           MPN='SMD1812P300TF', Manufacturer='Ruilon', LCSC='C21004', Assembly=HAND)
    bd.add('D', 'Diode:SS34', 'Diode_SMD:D_SMA', 'SS34', {'1': '+12V', '2': 'VIN_F'}, group,
           MPN='SS34', Manufacturer='MDD', LCSC='C8678', Assembly=HAND, Note='reverse-polarity protection')
    bd.C('22u', '+12V', 'GND', group, size='1206', MPN='generic 1206 22uF 25V X5R')


def phy(bd, group, pre='ETH'):
    """Microchip KSZ9031RNX gigabit PHY, RGMII at 3.3 V, with Pulse JK0654219NL magjack."""
    p = pre + '_'
    pins = {'1': '+3V3', '12': '+3V3', '16': '+3V3', '34': '+3V3', '40': '+3V3',
            '4': '+1V2_' + pre, '9': '+1V2_' + pre, '44': '+1V2_' + pre,
            '14': '+1V2_' + pre, '18': '+1V2_' + pre, '23': '+1V2_' + pre, '26': '+1V2_' + pre, '30': '+1V2_' + pre, '39': '+1V2_' + pre,
            '29': 'GND', '49': 'GND',
            '2': p + 'MDI_AP', '3': p + 'MDI_AN', '5': p + 'MDI_BP', '6': p + 'MDI_BN',
            '7': p + 'MDI_CP', '8': p + 'MDI_CN', '10': p + 'MDI_DP', '11': p + 'MDI_DN',
            '15': p + 'LED2', '17': p + 'LED1',
            '19': p + 'TXD0', '20': p + 'TXD1', '21': p + 'TXD2', '22': p + 'TXD3', '24': p + 'TXC', '25': p + 'TXCTL',
            '27': p + 'RXD3', '28': p + 'RXD2', '31': p + 'RXD1', '32': p + 'RXD0', '33': p + 'RXCTL', '35': p + 'RXC',
            '36': p + 'MDC', '37': p + 'MDIO', '38': p + 'INT_N', '42': p + 'RST_N',
            '45': p + 'XO', '46': p + 'XI', '48': p + 'ISET'}
    bd.add('U', 'Interface_Ethernet:KSZ9031RNXCA', 'Package_DFN_QFN:QFN-48-1EP_7x7mm_P0.5mm_EP5.6x5.6mm', 'KSZ9031RNXCA',
           pins, group, MPN='KSZ9031RNXCA', Manufacturer='Microchip', LCSC='C58758', DigiKey='KSZ9031RNXCA-ND',
           Assembly=REFLOW + ' (QFN exposed pad; hot air possible)')
    bd.R('12k1', p + 'ISET', 'GND', group)
    bd.add('Y', 'Device:Crystal_GND24', 'Crystal:Crystal_SMD_3225-4Pin_3.2x2.5mm', '25MHz 12pF',
           {'1': p + 'XI', '3': p + 'XO', '2': 'GND', '4': 'GND'}, group, MPN='X322525MOB4SI', Manufacturer='YXC',
           LCSC='C9006', Assembly=FINE)
    bd.C('18p', p + 'XI', 'GND', group)
    bd.C('18p', p + 'XO', 'GND', group)
    for s in ('RXD0', 'RXD1', 'RXD2', 'RXD3'):        # MODE[3:0] = 1111: RGMII, all capabilities
        bd.R('10k', p + s, '+3V3', group)
    bd.R('1k5', p + 'MDIO', '+3V3', group)
    bd.R('10k', p + 'INT_N', '+3V3', group)
    bd.R('10k', p + 'RST_N', '+3V3', group)
    ldo(bd, '+3V3', '+1V2_' + pre, 'AP2112K-1.2', group, 'C460310')
    decouple(bd, '+1V2_' + pre, 6, 1, group)
    decouple(bd, '+3V3', 4, 1, group)
    # magjack: MX1..4 pairs, centre taps to ground through 100 nF (KSZ9031 reference design)
    rj = {'11': p + 'MDI_AP', '10': p + 'MDI_AN', '4': p + 'MDI_BP', '5': p + 'MDI_BN', '3': p + 'MDI_CP', '2': p + 'MDI_CN',
          '8': p + 'MDI_DP', '9': p + 'MDI_DN', '12': p + 'CT1', '6': p + 'CT2', '1': p + 'CT3', '7': p + 'CT4',
          '16': p + 'LEDA_1', '15': p + 'LED1', '14': p + 'LEDA_2', '13': p + 'LED2', 'SH': 'GND'}
    bd.add('J', 'Connector:RJ45_JK0654219', 'Connector_RJ:RJ45_Pulse_JK0654219NL_Horizontal', 'JK0654219NL', rj, group,
           MPN='JK0654219NL', Manufacturer='Pulse Electronics', LCSC='C3179417', DigiKey='553-2285-ND', Assembly=HAND)
    for i in (1, 2, 3, 4):
        bd.C('100n', p + 'CT%d' % i, 'GND', group)
    bd.R('470', '+3V3', p + 'LEDA_1', group)
    bd.R('470', '+3V3', p + 'LEDA_2', group)
    return [p + s for s in ('TXD0', 'TXD1', 'TXD2', 'TXD3', 'TXC', 'TXCTL', 'RXD0', 'RXD1', 'RXD2', 'RXD3', 'RXC',
                            'RXCTL', 'MDC', 'MDIO', 'INT_N', 'RST_N')]


# xbus slot connector, Samtec HSEC8-130 (2 x 30, 0.8 mm). Same numbering on the socket and the card edge.
XBUS = {1: 'GND', 2: 'GND', 3: '+12V', 4: '+12V', 5: 'P3V3', 6: 'P3V3', 7: 'P3V3', 8: 'P3V3', 9: 'GND', 10: 'GND',
        11: 'PRSNT_N', 12: 'PERST_N', 13: 'GND', 14: 'IRQ_N', 15: 'SMB_SCL', 16: 'SMB_SDA', 17: 'GND', 18: 'GND',
        19: 'REFCLK', 20: 'GND', 21: 'GND', 22: 'TCK', 23: 'TMS', 24: 'TDI', 25: 'TDO', 26: 'GND', 27: 'GND',
        28: 'H2C_CLK', 29: 'GND', 30: 'H2C_D0', 31: 'H2C_D1', 32: 'GND', 33: 'H2C_D2', 34: 'H2C_D3', 35: 'GND',
        36: 'GND', 37: 'C2H_CLK', 38: 'GND', 39: 'C2H_D0', 40: 'C2H_D1', 41: 'GND', 42: 'C2H_D2', 43: 'C2H_D3',
        44: 'GND', 45: 'GND', 46: 'GND', 47: 'GND', 48: 'GND', 59: 'GND', 60: 'GND'}
XBUS_SIG = ['PRSNT_N', 'PERST_N', 'IRQ_N', 'SMB_SCL', 'SMB_SDA', 'REFCLK', 'TCK', 'TMS', 'TDI', 'TDO',
            'H2C_CLK', 'H2C_D0', 'H2C_D1', 'H2C_D2', 'H2C_D3', 'C2H_CLK', 'C2H_D0', 'C2H_D1', 'C2H_D2', 'C2H_D3']


def xbus_socket(bd, slot, group, p3v3='+3V3_SLOT'):
    pre = 'S%d_' % slot
    pins = {}
    for n, s in XBUS.items():
        pins[str(n)] = {'GND': 'GND', '+12V': '+12V', 'P3V3': p3v3}.get(s, pre + s)
    bd.add('J', 'Connector_Generic:Conn_02x30_Odd_Even',
           'Connector_Samtec_HSEC8:Samtec_HSEC8-130-01-X-DV-A_2x30_P0.8mm_Socket_AlignmentPins', 'xbus slot %d' % slot,
           pins, group, MPN='HSEC8-130-01-L-DV-A', Manufacturer='Samtec', LCSC='C6631482', DigiKey='SAM8876-ND',
           Assembly=FINE + ' (0.8 mm SMT, alignment pins)')
    bd.R('10k', pre + 'PRSNT_N', '+3V3', group)
    bd.R('10k', pre + 'IRQ_N', '+3V3', group)
    bd.R('4k7', pre + 'SMB_SCL', '+3V3', group)
    bd.R('4k7', pre + 'SMB_SDA', '+3V3', group)
    bd.C('100n', p3v3, 'GND', group)
    bd.C('22u', p3v3, 'GND', group, size='0805', MPN='generic 0805 22uF 10V X5R')
    return [pre + s for s in XBUS_SIG]


def xbus_edge(bd, group, use12v=False):
    pins = {}
    for n, s in XBUS.items():
        if s == '+12V' and not use12v:
            continue
        pins[str(n)] = {'GND': 'GND', '+12V': '+12V', 'P3V3': '+3V3', 'PRSNT_N': 'GND'}.get(s, 'X_' + s)
    bd.add('J', 'Connector_Generic:Conn_02x30_Odd_Even', 'Connector_Samtec_HSEC8:Samtec_HSEC8-130-X-X-DV_2x30_P0.8mm_Edge',
           'xbus edge', pins, group, MPN='(PCB card edge, ENIG/hard gold, 1.6 mm)', Manufacturer='-', Assembly='-')
    # card contract EEPROM on the slot SMBus, readable before link training
    bd.add('U', 'Memory_EEPROM:AT24CS02-SSHM', 'Package_SO:SOIC-8_3.9x4.9mm_P1.27mm', 'AT24C02D-SSHM-T',
           {'1': 'GND', '2': 'GND', '3': 'GND', '4': 'GND', '5': 'X_SMB_SDA', '6': 'X_SMB_SCL', '7': 'GND', '8': '+3V3'},
           group, MPN='AT24C02D-SSHM-T', Manufacturer='Microchip', LCSC='C34807', Assembly=HAND,
           Note='holds the card-contract capability (function class, API groups)')
    bd.C('100n', '+3V3', 'GND', group)
    bd.C('22u', '+3V3', 'GND', group, size='0805', MPN='generic 0805 22uF 10V X5R')
    return ['X_' + s for s in XBUS_SIG if s != 'PRSNT_N']
