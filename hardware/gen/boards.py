"""The five boards of the Kubernetes computer."""
from board import Board
import blocks as B
from ecp5 import Planner, fpga
from blocks import HAND, FINE, REFLOW

SYM_U = 'FPGA_Lattice:LFE5U-85F-8BG381x'      # caBGA381 ballout shared by LFE5U-25F/45F/85F (user I/O from the common set)
SYM_5G = 'FPGA_Lattice:LFE5UM5G-85F-8BG381x'


def main_board():
    bd = Board('ks-main', 'Kubernetes computer main board (ECP5-45F, 64 MB SDRAM, GbE, 2 xbus slots)')
    pl = Planner('LFE5U-25F')
    io = {}
    sd = B.sdram_nets('SD_', 2, 32)
    io.update(pl.group(sd, [2, 3]))
    eth = ['ETH_' + s for s in ('TXD0 TXD1 TXD2 TXD3 TXC TXCTL RXD0 RXD1 RXD2 RXD3 RXCTL MDC MDIO INT_N RST_N'.split())]
    io[pl.take('ETH_RXC', [6], pclk=True)] = 'ETH_RXC'
    io.update(pl.group(eth, [6, 7]))
    io[pl.take('CLK25', [7], pclk=True)] = 'CLK25'
    misc = ['UART_TX', 'UART_RX', 'I2C_SCL', 'I2C_SDA', 'RTC_INT_N', 'LED0', 'LED1', 'LED2', 'LED3', 'BTN_USER']
    io.update(pl.group(misc, [7, 6]))
    for s, bank in ((0, 0), (1, 1)):
        pre = 'S%d_' % s
        io[pl.take(pre + 'C2H_CLK', [bank], pclk=True)] = pre + 'C2H_CLK'
        sig = [pre + x for x in B.XBUS_SIG if x != 'C2H_CLK']
        io.update(pl.group(sig, [bank, 1 - bank, 7]))
    # Freerouting left these two inner balls unescaped next to the SDRAM fan-out; move them to the outer ring
    swap(io, {'SD_CLK0_R': 'U20', 'SD_DQM2': 'T20', 'SD_DQ15': 'U19'})
    fpga(bd, 'LFE5U-45F-6BG381C', SYM_U, 'LFE5U-45F', io, lcsc='C1551300', dk='220-2052-ND')
    B.fpga_support(bd)
    B.jtag_header(bd, 'FPGA_CFG')
    B.flash(bd)
    B.sdram(bd, 0, 'SDRAM', dq_base=0)
    B.sdram(bd, 1, 'SDRAM', dq_base=16)
    B.sdram_clk_series(bd, 'SD_', 2, 'SDRAM')
    B.osc(bd, 'CLK25', 'FPGA_CFG')
    B.phy(bd, 'ETH')
    # console: CH340C at 3.3 V, USB-C device port
    bd.add('U', 'Interface_USB:CH340C', 'Package_SO:SOIC-16_3.9x9.9mm_P1.27mm', 'CH340C',
           {'1': 'GND', '2': 'UART_RX', '3': 'UART_TX', '4': '+3V3', '5': 'USB_DP', '6': 'USB_DN', '16': '+3V3'},
           'CONSOLE', MPN='CH340C', Manufacturer='WCH', LCSC='C84681', Assembly=HAND)
    bd.C('100n', '+3V3', 'GND', 'CONSOLE')
    bd.add('J', 'Connector:USB_C_Receptacle_USB2.0_16P', 'Connector_USB:USB_C_Receptacle_HRO_TYPE-C-31-M-12', 'USB-C console',
           {'A1': 'GND', 'A12': 'GND', 'B1': 'GND', 'B12': 'GND', 'A4': 'VBUS', 'A9': 'VBUS', 'B4': 'VBUS', 'B9': 'VBUS',
            'A5': 'USB_CC1', 'B5': 'USB_CC2', 'A6': 'USB_DP_C', 'B6': 'USB_DP_C', 'A7': 'USB_DN_C', 'B7': 'USB_DN_C',
            'SH': 'GND'}, 'CONSOLE', MPN='TYPE-C-31-M-12', Manufacturer='Korean Hroparts', LCSC='C165948', Assembly=FINE)
    bd.R('5k1', 'USB_CC1', 'GND', 'CONSOLE')
    bd.R('5k1', 'USB_CC2', 'GND', 'CONSOLE')
    bd.add('U', 'Power_Protection:USBLC6-2SC6', 'Package_TO_SOT_SMD:SOT-23-6', 'USBLC6-2SC6',
           {'1': 'USB_DP_C', '6': 'USB_DP', '3': 'USB_DN_C', '4': 'USB_DN', '2': 'GND', '5': 'VBUS'}, 'CONSOLE',
           MPN='USBLC6-2SC6', Manufacturer='STMicroelectronics', LCSC='C7519', Assembly=FINE)
    bd.C('100n', 'VBUS', 'GND', 'CONSOLE')
    # RTC with coin-cell backup and the secure element on the management I2C bus
    bd.add('U', 'Timer_RTC:PCF8563T', 'Package_SO:SOIC-8_3.9x4.9mm_P1.27mm', 'PCF8563T',
           {'1': 'RTC_OSCI', '2': 'RTC_OSCO', '3': 'RTC_INT_N', '4': 'GND', '5': 'I2C_SDA', '6': 'I2C_SCL', '8': 'VRTC'},
           'RTC', MPN='PCF8563T/5,518', Manufacturer='NXP', LCSC='C7440', Assembly=HAND)
    bd.add('Y', 'Device:Crystal', 'Crystal:Crystal_SMD_3215-2Pin_3.2x1.5mm', '32.768kHz', {'1': 'RTC_OSCI', '2': 'RTC_OSCO'},
           'RTC', MPN='Q13FC13500004', Manufacturer='Epson', LCSC='C32346', Assembly=FINE)
    bd.add('D', 'Diode:BAT54C', 'Package_TO_SOT_SMD:SOT-23', 'BAT54C', {'1': '+3V3', '2': 'VBAT', '3': 'VRTC'}, 'RTC',
           MPN='BAT54C,215', Manufacturer='Nexperia', LCSC='C37704', Assembly=HAND)
    bd.add('BT', 'Device:Battery_Cell', 'Battery:BatteryHolder_Keystone_3000_1x12mm', 'CR1220', {'1': 'VBAT', '2': 'GND'},
           'RTC', MPN='3000', Manufacturer='Keystone', LCSC='C238097', DigiKey='36-3000-ND', Assembly=HAND)
    bd.C('100n', 'VRTC', 'GND', 'RTC')
    bd.R('10k', 'RTC_INT_N', '+3V3', 'RTC')
    bd.R('4k7', 'I2C_SCL', '+3V3', 'RTC')
    bd.R('4k7', 'I2C_SDA', '+3V3', 'RTC')
    bd.add('U', 'Security:ATECC608A-SSHDA', 'Package_SO:SOIC-8_3.9x4.9mm_P1.27mm', 'ATECC608B-SSHDA',
           {'4': 'GND', '5': 'I2C_SDA', '6': 'I2C_SCL', '8': '+3V3'}, 'RTC', MPN='ATECC608B-SSHDA-B',
           Manufacturer='Microchip', LCSC='C5444784', Assembly=HAND,
           Note='root of trust: holds the device key that signs the boot measurement; drop-in successor of ATECC608A')
    bd.C('100n', '+3V3', 'GND', 'RTC')
    # power tree
    B.power_in_12v(bd, 'POWER')
    B.buck_3v3(bd, '+12V', '+3V3', 'POWER', '3V3')
    B.buck_3v3(bd, '+12V', '+3V3_SLOT', 'POWER', '3V3S')
    B.buck_adj(bd, '+3V3', '+1V1', '100k', '120k', 'POWER', '1V1')
    B.ldo(bd, '+3V3', '+2V5', 'AP2112K-2.5', 'POWER', 'C176945')
    B.power_led(bd, '+3V3', 'POWER')
    B.leds(bd, ['LED0', 'LED1', 'LED2', 'LED3'], 'UI')
    B.button(bd, 'BTN_USER', 'UI')
    for s in (0, 1):
        B.xbus_socket(bd, s, 'SLOT%d' % s)
    B.testpoints(bd, ['+12V', '+3V3', '+3V3_SLOT', '+2V5', '+1V1', '+1V2_ETH', 'GND', 'FPGA_DONE', 'FPGA_INITN', 'UART_TX'], 'TEST')
    B.mounting(bd, 4)
    bd.meta['io'] = {v: k for k, v in io.items()}
    return bd


def swap(io, swaps):
    """Move nets to other balls after Freerouting reported them as hard to escape."""
    inv = {n: b for b, n in io.items()}
    for net, ball in (swaps or {}).items():
        assert ball not in io, (net, ball)
        del io[inv[net]]
        io[ball] = net


def card_common(bd, pl, device, value, lcsc, dk, extra_io, xbus_banks=(6, 7), vcc='+1V1', fpga_sym=SYM_U, serdes=None,
                use12v=False, swaps=None):
    io = {}
    sd = B.sdram_nets('SD_', 1, 16)
    io.update(pl.group(sd, [2, 3]))
    io[pl.take('X_H2C_CLK', [xbus_banks[0]], pclk=True)] = 'X_H2C_CLK'
    io[pl.take('X_REFCLK', [xbus_banks[0]], pclk=True)] = 'X_REFCLK'
    x = [n for n in B.xbus_edge(bd, 'EDGE', use12v) if n not in ('X_H2C_CLK', 'X_REFCLK', 'X_TCK', 'X_TMS', 'X_TDI', 'X_TDO')]
    io.update(pl.group(x, list(xbus_banks)))
    io[pl.take('CLK25', [7], pclk=True)] = 'CLK25'
    io.update(pl.group(['LED0', 'LED1', 'LED2', 'LED3', 'BTN_USER'], [7, 0]))
    io.update(extra_io)
    swap(io, swaps)
    fpga(bd, value, fpga_sym, device, io, vcc=vcc, lcsc=lcsc, dk=dk, serdes=serdes,
         extra={})
    # the slot JTAG chain is the FPGA JTAG port; the header is for bring-up outside a slot
    for s in ('TCK', 'TMS', 'TDI', 'TDO'):
        bd.R('0', 'X_' + s, 'JTAG_' + s, 'FPGA_CFG')
    B.fpga_support(bd, vcc=vcc)
    B.jtag_header(bd, 'FPGA_CFG')
    B.flash(bd)
    B.sdram(bd, 0, 'SDRAM', dq_base=0)
    B.sdram_clk_series(bd, 'SD_', 1, 'SDRAM')
    B.osc(bd, 'CLK25', 'FPGA_CFG')
    B.leds(bd, ['LED0', 'LED1', 'LED2', 'LED3'], 'UI')
    B.button(bd, 'BTN_USER', 'UI')
    B.power_led(bd, '+3V3', 'POWER')
    bd.meta['io'] = {v: k for k, v in io.items()}
    return io


def card_power(bd, vcc='+1V1', rt='100k', rb='120k'):
    B.buck_adj(bd, '+3V3', vcc, rt, rb, 'POWER', vcc.strip('+'))
    B.ldo(bd, '+3V3', '+2V5', 'AP2112K-2.5', 'POWER', 'C176945')


def generic_card():
    bd = Board('ks-card', 'xbus function card (ECP5-25F, 32 MB SDRAM): policy, identity, GitOps, observability, managed services')
    pl = Planner('LFE5U-25F')
    card_common(bd, pl, 'LFE5U-25F', 'LFE5U-25F-6BG381C', 'C1550697', '220-2047-ND', {}, swaps={'SD_A11': 'M20'})
    card_power(bd)
    B.testpoints(bd, ['+3V3', '+2V5', '+1V1', 'GND', 'FPGA_DONE'], 'TEST')
    B.mounting(bd, 2)
    return bd


def net_card():
    bd = Board('ks-card-net', 'xbus cluster network card (ECP5-25F, KSZ9031 GbE PHY): the Cilium-card datapath')
    pl = Planner('LFE5U-25F')
    eth = ['ETH_' + s for s in ('TXD0 TXD1 TXD2 TXD3 TXC TXCTL RXD0 RXD1 RXD2 RXD3 RXCTL MDC MDIO INT_N RST_N'.split())]
    io = {pl.take('ETH_RXC', [0], pclk=True): 'ETH_RXC'}
    io.update(pl.group(eth, [0, 1]))
    card_common(bd, pl, 'LFE5U-25F', 'LFE5U-25F-6BG381C', 'C1550697', '220-2047-ND', io)
    B.phy(bd, 'ETH')
    card_power(bd)
    B.testpoints(bd, ['+3V3', '+2V5', '+1V1', '+1V2_ETH', 'GND', 'FPGA_DONE'], 'TEST')
    B.mounting(bd, 2)
    return bd


def storage_card():
    bd = Board('ks-card-nvm', 'xbus storage card (ECP5-25F, microSD in 4-bit SD mode, 16 MB journal flash)')
    pl = Planner('LFE5U-25F')
    sdn = ['SD_CARD_CLK', 'SD_CARD_CMD', 'SD_CARD_D0', 'SD_CARD_D1', 'SD_CARD_D2', 'SD_CARD_D3']
    jn = ['JRNL_CS_N', 'JRNL_CLK', 'JRNL_MOSI', 'JRNL_MISO', 'JRNL_WP_N', 'JRNL_HOLD_N']
    io = pl.group(sdn + jn, [0, 1])
    card_common(bd, pl, 'LFE5U-25F', 'LFE5U-25F-6BG381C', 'C1550697', '220-2047-ND', io)
    bd.add('J', 'Connector:Micro_SD_Card', 'Connector_Card:microSD_HC_Molex_104031-0811', 'microSD',
           {'1': 'SD_CARD_D2', '2': 'SD_CARD_D3', '3': 'SD_CARD_CMD', '4': '+3V3', '5': 'SD_CARD_CLK', '6': 'GND',
            '7': 'SD_CARD_D0', '8': 'SD_CARD_D1', 'SH': 'GND'}, 'NVM', MPN='104031-0811', Manufacturer='Molex',
           LCSC='C585350', DigiKey='WM6357CT-ND', Assembly=FINE)
    for n in ('SD_CARD_CMD', 'SD_CARD_D0', 'SD_CARD_D1', 'SD_CARD_D2', 'SD_CARD_D3'):
        bd.R('10k', n, '+3V3', 'NVM')
    B.decouple(bd, '+3V3', 1, 1, 'NVM')
    B.flash(bd, 'NVM', prefix='JRNL')
    card_power(bd)
    B.testpoints(bd, ['+3V3', '+2V5', '+1V1', 'GND', 'FPGA_DONE'], 'TEST')
    B.mounting(bd, 2)
    return bd


def pcie_card():
    bd = Board('ks-card-pcie', 'xbus PCIe adapter card (ECP5-5G-25F SerDes to a PCIe x1 slot) for the GPU scenario')
    pl = Planner('LFE5UM5G-25F')
    sig = ['PCIE_PERST_N', 'PCIE_WAKE_N', 'PCIE_PRSNT2_N', 'PCIE_SMCLK', 'PCIE_SMDAT']
    io = pl.group(sig, [0, 1])
    # SerDes DCU0 channel 0 and its reference clock (dedicated balls)
    serdes_io = {'W4': 'PCIE_HTX_P', 'W5': 'PCIE_HTX_N', 'Y5': 'PCIE_HRX_P', 'Y6': 'PCIE_HRX_N',
                 'Y11': 'REFCLK100_FPGA_P', 'Y12': 'REFCLK100_FPGA_N'}
    io.update(serdes_io)
    card_common(bd, pl, 'LFE5UM5G-25F', 'LFE5UM5G-25F-8BG381C', 'C1550858', '220-2215-ND', io, vcc='+1V2',
                fpga_sym=SYM_5G, serdes='+1V2_SERDES', use12v=True)
    # VCCAUXA0 is 2.5 V (handled by the FPGA block), the quiet SerDes 1.2 V comes from its own LDO
    B.ldo(bd, '+3V3', '+1V2_SERDES', 'AP2112K-1.2', 'POWER', 'C460310')
    B.decouple(bd, '+1V2_SERDES', 4, 1, 'FPGA_DEC', side='B')
    # host transmitter AC coupling; the add-in card couples its own transmitter
    bd.C('220n', 'PCIE_HTX_P', 'PCIE_TX_P', 'PCIE')
    bd.C('220n', 'PCIE_HTX_N', 'PCIE_TX_N', 'PCIE')
    bd.C('100n', 'REFCLK100_FPGA_P', 'REFCLK_OSC_P', 'PCIE')
    bd.C('100n', 'REFCLK100_FPGA_N', 'REFCLK_OSC_N', 'PCIE')
    bd.R('100', 'REFCLK_OSC_P', 'REFCLK_OSC_N', 'PCIE')
    for net, lab, mpn, mfr, lc in (('REFCLK_OSC', 'LVDS', 'SiT9121AI-2B1-33E100.000000', 'SiTime', 'C830441'),
                                   ('PCIE_REFCLK', 'HCSL', 'AX3HAF1-100.0000T', 'Abracon', 'C2003932')):
        bd.add('X', 'Oscillator:SiT9365xx-xBx-xxE', 'Oscillator:Oscillator_SMD_SiTime_SiT9121-6Pin_3.2x2.5mm', '100MHz ' + lab,
               {'1': '+3V3', '3': 'GND', '4': net + '_P', '5': net + '_N', '6': '+3V3'}, 'PCIE', MPN=mpn,
               Manufacturer=mfr, LCSC=lc, Assembly=FINE + ' (6-pad 3225)',
               Note='generic 6-pin differential XO symbol: 1 OE, 2 NC, 3 GND, 4 OUT+, 5 OUT-, 6 VDD')
        bd.C('100n', '+3V3', 'GND', 'PCIE')
    for n in ('PCIE_REFCLK_P', 'PCIE_REFCLK_N'):   # HCSL source termination to ground
        bd.R('49R9', n, 'GND', 'PCIE')
    bd.add('J', 'Connector:Bus_PCI_Express_x1', 'ks_pcie:CONN-TH_36P-P2.00_10018783-11110TLF', 'PCIe x1 slot',
           {'A1': 'GND', 'B17': 'PCIE_PRSNT2_N', 'A2': '+12V', 'A3': '+12V', 'B1': '+12V', 'B2': '+12V', 'B3': '+12V',
            'A9': '+3V3', 'A10': '+3V3', 'B8': '+3V3', 'B10': '+3V3', 'A11': 'PCIE_PERST_N', 'B11': 'PCIE_WAKE_N',
            'A13': 'PCIE_REFCLK_P', 'A14': 'PCIE_REFCLK_N', 'B14': 'PCIE_TX_P', 'B15': 'PCIE_TX_N',
            'A16': 'PCIE_HRX_P', 'A17': 'PCIE_HRX_N', 'B5': 'PCIE_SMCLK', 'B6': 'PCIE_SMDAT',
            **{n: 'GND' for n in ('A4', 'A12', 'A15', 'A18', 'B4', 'B7', 'B13', 'B16', 'B18')}},
           'PCIE', MPN='10018783-11110TLF', Manufacturer='Amphenol ICC', LCSC='C598487', Assembly=HAND + ' (through-hole)',
           Note='footprint converted from the LCSC/EasyEDA model of this part (hardware/lib/ks_pcie.pretty)')
    for n in ('PCIE_WAKE_N', 'PCIE_PRSNT2_N', 'PCIE_SMCLK', 'PCIE_SMDAT', 'PCIE_PERST_N'):
        bd.R('10k', n, '+3V3', 'PCIE')
    B.decouple(bd, '+12V', 1, 0, 'PCIE')
    bd.C('22u', '+12V', 'GND', 'PCIE', size='1206', MPN='generic 1206 22uF 25V X5R')
    card_power(bd, vcc='+1V2', rt='100k', rb='100k')
    B.testpoints(bd, ['+12V', '+3V3', '+2V5', '+1V2', '+1V2_SERDES', 'GND', 'FPGA_DONE'], 'TEST')
    B.mounting(bd, 2)
    return bd


ALL = {'ks-main': main_board, 'ks-card': generic_card, 'ks-card-net': net_card, 'ks-card-nvm': storage_card,
       'ks-card-pcie': pcie_card}
