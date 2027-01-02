# Bringing up the Kubernetes computer on its boards

This is the procedure for the first power-on of an assembled set of boards: the main board `ks-main` and
the xbus cards. No board of this design has been manufactured or powered in this project, so every step
below is a procedure with the values it should show, taken from the schematics and the datasheets of the
parts, not a record of a bring-up that took place. Where a step depends on gateware or firmware that does
not exist yet for the physical boards, the step says so.

## What you need

- A 12 V DC supply with a 5.5/2.1 mm barrel plug (centre positive) and an adjustable current limit. A bench
  supply is best for the first power-on.
- A multimeter.
- A JTAG cable that openFPGALoader drives. The procedure uses an FT232H breakout (`-c ft232`); an FT2232H
  board works with `-c ft2232`. openFPGALoader v1.2.0 (released 2026-10-18) lists both cables and the
  ECP5 family, including LFE5U-25/45 and LFE5UM5G-25, with SRAM loading and flash programming.
- A USB-C cable for the console and a serial terminal (`picocom`, `minicom` or `screen`).
- For the last step, an Ethernet cable to a network with a DHCP server, and `kubectl`.
- The OSS CAD Suite (Yosys, nextpnr-ecp5, ecppack, openFPGALoader) to build and load bitstreams.

## 1. Before power: resistance to ground

With the board unpowered, measure the resistance from each rail test point to the `TP_GND` pad. A reading
near zero ohms means a short (usually a solder bridge under a regulator or the BGA) and the board must not
be powered. The test points are copper pads labelled on the assembly drawing
(`<board>/docs/<board>-assembly-top.pdf`).

| Test point | Rail | Fed by |
|---|---|---|
| `TP_12V` | +12V after the polyfuse and the reverse-polarity diode | barrel jack J4 (main board only) |
| `TP_3V3` | +3V3, FPGA I/O banks, SDRAM, flash, PHY I/O | AP63203 buck (main) or the xbus slot (cards) |
| `TP_3V3_SLOT` | +3V3 for both xbus slots | second AP63203 buck (main board only) |
| `TP_2V5` | +2V5, FPGA VCCAUX | AP2112K-2.5 LDO |
| `TP_1V1` | +1V1, FPGA core (LFE5U) | TLV62569 buck, 0.6 V x (1 + 100k/120k) = 1.100 V |
| `TP_1V2` | +1V2, FPGA core (LFE5UM5G on the PCIe card) | TLV62569 buck, 0.6 V x (1 + 100k/100k) = 1.200 V |
| `TP_1V2_SERDES` | SerDes supplies of the LFE5UM5G (PCIe card) | AP2112K-1.2 LDO |
| `TP_1V2_ETH` | KSZ9031 core and analog 1.2 V | AP2112K-1.2 LDO |

## 2. First power-on of the main board

Set the supply to 12.0 V with a low current limit, connect it with no card in the slots, and switch on. The
red power LED next to the regulators lights when +3V3 is present. If the supply goes into current limit,
switch off and look for a short before raising the limit.

Measure each rail at its test point. The limits are the recommended operating conditions of the parts
that the rail feeds:

| Test point | Nominal | Acceptable range | Limit taken from |
|---|---|---|---|
| `TP_12V` | 12 V minus about 0.4 V diode drop | 10.8 to 12.0 V | AP63203 input range 3.8 to 32 V |
| `TP_3V3`, `TP_3V3_SLOT` | 3.30 V | 3.135 to 3.465 V | ECP5 VCCIO 3.3 V +/-5 % |
| `TP_2V5` | 2.50 V | 2.375 to 2.625 V | ECP5 VCCAUX 2.5 V +/-5 % |
| `TP_1V1` | 1.10 V | 1.045 to 1.155 V | ECP5 VCC 1.1 V +/-5 % |
| `TP_1V2_ETH` | 1.20 V | 1.14 to 1.26 V | KSZ9031 1.2 V supply +/-5 % |

An unconfigured ECP5 pulls `INITN` high when its configuration logic is ready and then tries to boot from
the SPI flash. On a board with an empty flash `DONE` (test point `TP_FPGA_DONE`) stays low: this is the
expected state before the first bitstream.

## 3. JTAG: detect the FPGA

Wire the FT232H to the six-pin JTAG header J1 of the main board. The header pinout is printed in the
schematic: pin 1 VREF (3.3 V from the board), 2 TDO, 3 TDI, 4 TMS, 5 TCK, 6 GND. The FT232H MPSSE pins are
AD0 = TCK, AD1 = TDI (data out of the cable), AD2 = TDO (data into the cable), AD3 = TMS.

```sh
openFPGALoader -c ft232 --detect
```

The cable reads the IDCODE of the FPGA. The expected values, from the Project Trellis device database, are:

| Board | FPGA | IDCODE |
|---|---|---|
| `ks-main` | LFE5U-45F-6BG381C | 0x41112043 |
| `ks-card`, `ks-card-net`, `ks-card-nvm` | LFE5U-25F-6BG381C | 0x41111043 |
| `ks-card-pcie` | LFE5UM5G-25F-8BG381C | 0x81111043 |

A wrong IDCODE or all ones means the JTAG wiring, the 3.3 V VREF or the FPGA solder joints are at fault.

## 4. Load a bitstream into the FPGA

Each board folder holds an ECP5 constraint file, `<board>.lpf`, generated from the same description as the
schematic. It places every FPGA signal of the board (SDRAM, RGMII, xbus slots, LEDs, clock) on its ball and
sets the I/O standard to LVCMOS33. A gateware top level for the physical boards, which instantiates the
machine's RTL blocks (`rtl/`) behind a RISC-V SoC with the SDRAM controller, does not exist yet; the first bitstream to load is therefore `blink.v` from
this directory, which counts on the four LEDs with the 25 MHz clock. The first three commands below were run with the
OSS CAD Suite of 2027-01-01 for `ks-main`, `ks-card` and `ks-card-pcie` (`logs/hw/blink/`), run from the
board folder:

```sh
yosys -p "synth_ecp5 -top blink -json blink.json" ../blink.v
nextpnr-ecp5 --45k --package CABGA381 --lpf ks-main.lpf --json blink.json --textcfg blink.config
ecppack blink.config blink.bit
openFPGALoader -c ft232 blink.bit            # loads SRAM; lost at power-off
```

Use `--25k` for the cards and `--um5g-25k` for the PCIe card. When the bitstream is loaded, `DONE` goes
high and the LEDs blink.

## 5. Flash the boot ROM and the signed desired state

The 16 MB W25Q128 on every board holds three regions. The ECP5 reads its bitstream from offset 0 at power-on
(SPI master mode, CFG[2:0] = 010, set by resistors). The boot controller (`rtl/boot`) reads the image header
that follows, streams the firmware and the desired-state bundle into SHA-256 and compares the digest with
the fused reference before it releases the CPU complex.

| Offset | Size | Content |
|---|---|---|
| 0x000000 | 2 MB | ECP5 bitstream |
| 0x200000 | 6 MB | boot image: header, firmware of the CPU complex |
| 0x800000 | 8 MB | signed desired state (the bundle the boot controller measures) |

openFPGALoader writes the flash through the FPGA:

```sh
openFPGALoader -c ft232 -f ks-main.bit                                  # bitstream at offset 0
openFPGALoader -c ft232 -f -o 0x200000 --file-type bin boot-image.bin   # firmware image
openFPGALoader -c ft232 -f -o 0x800000 --file-type bin desired-state.bin
```

The offsets are the ones this document assigns; the image format is the one `rtl/boot/README.md` defines.

## 6. First serial console output

Connect the USB-C port of the main board to the computer. The CH340C appears as a USB serial device
(`/dev/ttyUSB0` on Linux, `/dev/cu.usbserial-*` on macOS). Open it at 115200 baud, 8N1; with the 25 MHz
board clock the board gateware sets the divisor `div` of `rtl/uart` to 217, which gives 115,207 baud, 0.006 %
from the nominal rate:

```sh
picocom -b 115200 /dev/ttyUSB0
```

Press the PROGRAMN button to reload the FPGA from flash. A good boot of the boot controller prints, each
line ending with CR LF, `KS BOOT`, `BIST OK`, `HASH OK`, `REPLAY OK` and `SERVING`. A boot that stops prints
`HALT E<code>`; the codes are listed in `rtl/boot/README.md` (for example, code E5, `HASH BAD`, means that the
firmware or the bundle differ from the fused digest).

## 7. First `kubectl get nodes`

Plug the Ethernet cable into the RJ45 of the main board. When the firmware serves the Kubernetes API, the
board takes an address by DHCP and prints it on the console; the API listens on port 6443:

```sh
kubectl --server https://<board-address>:6443 --insecure-skip-tls-verify get nodes
```

The firmware of the CPU complex for the physical board is not written yet. Today the same API runs on the
emulated chip: `emu/` runs kube-apiserver on the Verilated object store engine, and the log
`logs/emu/milestone1-kubectl.log` records `kubectl` working against it.

## 8. Cards

Switch off before inserting or removing a card: the slots are not designed for hot plugging, although the
RTL models surprise removal. Insert a card, power on and check `TP_3V3`, `TP_2V5` and `TP_1V1` (or
`TP_1V2`) on the card. The card's FPGA sits on the slot JTAG lines, which the main-board FPGA drives; for
bring-up outside a slot, use the card's own six-pin header, powered by 3.3 V on the `TP_3V3` pad. The
card-contract EEPROM (AT24C02D at address 0x50 on the slot SMBus) can be read before link training;
program it with the contract of the card's function before the first insertion.
