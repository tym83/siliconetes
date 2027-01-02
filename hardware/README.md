# Hardware package of the Kubernetes computer

This directory holds what is needed to order and assemble the Kubernetes computer as printed circuit
boards: KiCad schematics and layouts, fabrication files (Gerber, drill, pick-and-place), bills of materials
with order numbers and stock levels, FPGA pin constraints, and the bring-up procedure
([BRINGUP.md](BRINGUP.md)). The machine's blocks are written in RTL (`rtl/`), and until a chip exists
they run on FPGAs, so every board carries a Lattice ECP5, the largest FPGA family that the open toolchain
(Yosys, nextpnr, Project Trellis) supports for place and route and bitstream generation.

**No board of this design has been manufactured, assembled or powered in this project.** Every result
below comes from software checks: KiCad's electrical rules check (ERC) and design rules check (DRC),
routing by Freerouting, place and route of the pin plans in nextpnr-ecp5, and a stock check on the LCSC
and JLCPCB part catalogues. Signal integrity of the SDRAM, RGMII and PCIe lines has not been simulated,
and the boards have not been reviewed by a second engineer.

## Boards

The machine is a main board with two expansion slots and a family of cards. The slot, called xbus, is a
Samtec HSEC8 card-edge socket (2 x 30 contacts, 0.8 mm pitch) with its own pinout, described below; it is
not PCIe electrically. Each card carries its own ECP5, so a function of the machine (network card,
NetworkPolicy engine, PostgreSQL offload, storage) is a bitstream loaded onto a card.

| Board | Role | FPGA | Memory and I/O |
|---|---|---|---|
| `ks-main` | main board: object store engine, watch fabric, reconcilers, boot controller, xbus host | LFE5U-45F-6BG381C | 64 MB SDRAM (two W9825G6KH, 32-bit bus), 16 MB SPI flash, gigabit Ethernet (KSZ9031 + RJ45 with magnetics), USB-C serial console (CH340C), RTC with a CR1220 cell (PCF8563), secure element ATECC608B, JTAG, 12 V input, two xbus slots |
| `ks-card` | generic card for functions without their own connector: NetworkPolicy engine (`rtl/netpol`), PostgreSQL offload (`rtl/pgcard`), reconcilers, identity | LFE5U-25F-6BG381C | 32 MB SDRAM, 16 MB flash, card-contract EEPROM, JTAG |
| `ks-card-net` | network card (`rtl/netcard`) | LFE5U-25F-6BG381C | as `ks-card`, plus a second KSZ9031 gigabit PHY and RJ45 |
| `ks-card-nvm` | storage card | LFE5U-25F-6BG381C | as `ks-card`, plus a microSD socket in 4-bit SD mode and a second 16 MB flash for the journal |
| `ks-card-pcie` | adapter from xbus to a PCIe x1 slot for the GPU scenario (`rtl/gpu`) | LFE5UM5G-25F-8BG381C (with SerDes) | as `ks-card`, plus a PCIe x1 slot, 100 MHz reference clocks and 12 V from the xbus edge |

NVMe needs PCIe Gen3 lanes that the ECP5 cannot provide, so the storage card uses microSD, which an ECP5
drives directly. The PCIe card works as a root port with one Gen1 lane through the ECP5-5G SerDes; the
open LitePCIe core provides an ECP5 endpoint but no ECP5 root port, so that gateware has to be written
before a GPU can be attached, and the slot uses separate reference clocks for the host and the card
(SRNS), which some cards do not accept.

## Status of the checks

| Board | Copper layers | Size, mm | Footprints | Vias | ERC | DRC (with schematic parity) | Pin plan in nextpnr |
|---|---|---|---|---|---|---|---|
| `ks-main` | 6 | 150 x 115 | 172 | 767 | 0 errors, 0 warnings | 0 violations, 0 unconnected | passed |
| `ks-card` | 6 | 70 x 80 | 83 | 451 | 0 errors, 0 warnings | 0 violations, 0 unconnected | passed |
| `ks-card-net` | 6 | 70 x 116 | 118 | 556 | 0 errors, 0 warnings | 0 violations, 0 unconnected | passed |
| `ks-card-nvm` | 6 | 70 x 98 | 96 | 514 | 0 errors, 0 warnings | 0 violations, 0 unconnected | passed |
| `ks-card-pcie` | 6 | 70 x 102 | 112 | 524 | 0 errors, 0 warnings | 0 violations, 0 unconnected | passed |

ERC and DRC were run with `--severity-all` (errors and warnings) by KiCad 10.0.9 (`kicad/kicad:10.0.9-full`)
with the fabrication rules written into each `.kicad_pro`: 0.1 mm minimum track and clearance, 0.2 mm
drill, 0.4 mm minimum via diameter, 0.3 mm copper to board edge. These fit the six-layer process of JLCPCB. KiCad's default ERC settings skip a few checks, such as footprint filters; the reports list
them under "Ignored checks". DRC was run
with `--schematic-parity`, so the layout matches the schematic net by net. The reports are next to each
board (`<board>-erc.rpt`, `<board>-drc.rpt`) and in `logs/hw/<board>/`, together with the Freerouting log.

The pin plan of each board (`<board>.lpf`) was checked by placing and routing a test design that drives
every constrained pin with Yosys 0.72+165 and nextpnr-ecp5 0.11.1 (OSS CAD Suite 2027-01-01); all five
plans passed, and the logs are in `logs/hw/<board>/lpf-check-nextpnr.log`.

## Two ways to build

**Assembled boards.** Send `fab/<board>-gerbers.zip`, `fab/<board>-bom-jlcpcb.csv` and
`fab/<board>-cpl-jlcpcb.csv` to a fabricator with assembly, for example JLCPCB: six layers, 1.6 mm, ENIG
finish (needed for the 0.8 mm BGA and for the gold fingers of the cards), and, for the cards, bevelled
edge connector. The CPL file is KiCad's position file in JLCPCB's column format; the assembler's preview
should be checked for rotation of polarised parts before the order is confirmed, because rotation
conventions differ between libraries. The FPGA is a BGA and can only be placed by reflow, so this route
is the practical one for every board.

**Bare boards and hand assembly.** Order only the bare boards from the Gerber archive and buy the parts
from the BOM (`fab/<board>-bom.csv`, with LCSC and Digi-Key numbers). The `Assembly` column of the BOM
marks each part. Parts marked `hand` (0603 and larger passives, SOIC and SOT-23 packages, headers and
jacks) solder with an ordinary iron. Parts marked `hand (fine tip)` (0402 passives, the TSOP-II SDRAM with
0.8 mm pitch, the 0.8 mm xbus socket) need flux, a fine tip and a magnifier. Parts marked `reflow only` are
the ECP5 BGA, which needs a stencil, solder paste and a reflow oven or a hot plate, with X-ray inspection
recommended afterwards, and the QFN of the Ethernet PHY, whose exposed pad can also be soldered with hot air.
A mixed route works well: order the boards with only the BGA, the PHY and the SDRAM assembled,
and solder the rest by hand.

## Bill of materials and cost

| Board | Parts | BOM lines | Parts cost, USD | Spend for one board, USD | Of it, FPGA, USD |
|---|---|---|---|---|---|
| `ks-main` | 158 | 49 | 54.78 | 72.44 | 9.88 |
| `ks-card` | 75 | 25 | 46.80 | 57.60 | 37.50 |
| `ks-card-net` | 109 | 33 | 57.17 | 69.80 | 37.50 |
| `ks-card-nvm` | 88 | 26 | 49.68 | 60.46 | 37.50 |
| `ks-card-pcie` | 102 | 32 | 42.08 | 55.48 | 20.18 |

The card size includes the 5 mm edge tab. A minimal machine (main board, network card and a generic card for
the policy engine) costs 158.75 USD in parts at one piece each.

The parts cost is the sum of unit prices at LCSC for one board, at the price break that the minimum order
quantity of each part requires; the spend column is what one actually pays for one board, because LCSC
sells small passives in cut tape of 100 pieces and more. PCB fabrication and assembly fees are not
included. Prices and stock were read from the public LCSC product records and the JLCPCB parts search on
2027-01-02 at 00:26 UTC; the full record is `logs/hw/stock-check.json`.

Three parts had no stock at LCSC on that date. The ECP5 FPGAs in the caBGA381 package were out of stock
in every speed grade except one piece of LFE5U-25F-6BG381C, and the Pulse JK0654219NL RJ45 with magnetics
was out of stock as well. Both are regular catalogue parts at Digi-Key and Mouser (the BOM gives the
Digi-Key numbers), but those catalogues block automated queries, so their stock was not checked. The
AP63203 regulator was out of stock at LCSC and in stock at JLCPCB assembly (219 pieces).

## xbus slot pinout

| Contact | Signal | Contact | Signal |
|---|---|---|---|
| 1, 2 | GND | 3, 4 | +12V (used by `ks-card-pcie` only) |
| 5 to 8 | +3V3 from the main board | 9, 10 | GND |
| 11 | PRSNT_N (card ties it to GND) | 12 | PERST_N |
| 14 | IRQ_N (open drain) | 15, 16 | SMB_SCL, SMB_SDA (card-contract EEPROM at 0x50) |
| 19 | REFCLK (25 MHz) | 22 to 25 | TCK, TMS, TDI, TDO (card FPGA JTAG) |
| 28 | H2C_CLK | 30, 31, 33, 34 | H2C_D0 to H2C_D3 (host to card) |
| 37 | C2H_CLK | 39, 40, 42, 43 | C2H_D0 to C2H_D3 (card to host) |
| 13, 17, 18, 20, 21, 26, 27, 29, 32, 35, 36, 38, 41, 44 to 48, 59, 60 | GND | 49 to 58 | reserved |

The RTL of the bus (`rtl/xbus`) models presence, link training with 3-bit symbols and a parallel request
channel. On the boards the same link travels as two source-synchronous 4-bit channels, one per direction,
so a framing layer that serialises the symbols and requests onto the four data lines is part of the board
gateware and has not been written yet.

## Off-the-shelf boards

The same RTL can be brought up on a ready ECP5 board before any of these boards is ordered. The list
below was checked on 2027-01-01 and 2027-01-02 (`logs/hw/research-2027-01-02.md`).

| Board | FPGA | Notes |
|---|---|---|
| Colorlight i5 / i9 | LFE5U-25F / LFE5U-45F in caBGA381 | SODIMM module with SDRAM and two gigabit PHYs; sold on AliExpress, price and stock not confirmed because the store blocks automated queries |
| ULX3S | LFE5U-12F to 85F | SDRAM, microSD, USB, open hardware; sold through Crowd Supply and Mouser (stock not confirmed) |
| ButterStick | LFE5UM5G-85F | DDR3, gigabit Ethernet, SYZYGY ports; the GroupGets store page returned 404 |
| OrangeCrab | LFE5U-25F / 85F | DDR3, Feather format; 1BitSquared lists both versions as not available |
| Lattice ECP5-5G Evaluation Board | LFE5UM5G-85F | SerDes on SMA and a PCIe edge, the reference for the PCIe card; price not confirmed |

## ASIC route

The blocks can also go to silicon through open shuttles. The offers below were read from the primary
pages on 2027-01-02; copies of the pages are in `logs/hw/web/`.

| Shuttle | Process | Price | Dates |
|---|---|---|---|
| Tiny Tapeout TTIHP27a | IHP SG13G2 (130 nm SiGe BiCMOS) | 80 EUR per tile, a devkit board 300 EUR (calculator at app.tinytapeout.com) | open since 2026-12-10, closes 2027-03-08, chips expected 2027-07-12 |
| Tiny Tapeout, next runs | GF180MCU and SKY130 | as above | TTGF27a April 2027, TTSKY27a May 2027, TTGF27b July 2027 (estimates on tinytapeout.com/chips) |
| ChipFoundry chipIgnite | SKY130 | USD 14,950 per tapeout (up to 15 mm² with a RISC-V SoC, 100 QFN samples) | CI2705: commitment 2027-03-20, tapeout 2027-05-19, delivery 2027-11-03 |
| IHP open source MPW | SG13G2 / SG13CMOS5L | 2,800 EUR per mm² (SG13G2), 1,500 EUR per mm² (CMOS5L, minimum 90 mm² for the run) | SG13G2 registration 2027-03-29; CMOS5L 2027-03-01 |
| wafer.space | GF180MCU | from USD 2,000 for 1,000 dies (quarter slot, early bird) to USD 8,000 (full slot) | run 3 closed on 2026-12-16; the next run is not announced |

A Tiny Tapeout tile measures 161.00 x 111.52 µm on SKY130, 202.08 x 154.98 µm on IHP SG13G2 and
346.64 x 160.72 µm on GF180MCU (`tile_sizes.yaml` in TinyTapeout/tt-support-tools), and designs of up to
several tiles can be bought. 

The Tiny Tapeout FAQ puts a SKY130 tile at about 1000 digital logic gates. To see which blocks fit,
every RTL unit was synthesised with Yosys 0.72+165 without a PDK and mapped to two-input gates,
multiplexers and flip-flops (`logs/hw/gates/gates.out`, script `logs/hw/gates/gates.sh`). A flip-flop
takes several times the area of a gate in a standard-cell library, so the counts place a block roughly
and the placed SKY130 area from `eda/` decides the final tile count; those areas were not yet recorded in
`logs/eda/` when this package was made.

| Unit | Cells | Of them flip-flops | Tiny Tapeout fit on SKY130 |
|---|---|---|---|
| `uart` | 792 | 215 | one tile |
| `pgcard/crc32c` | 1,231 | 65 | two tiles |
| `rtc` | 1,403 | 307 | two tiles |
| `evt` | 1,624 | 196 | two to four tiles |
| `gpu` (card model) | 1,939 | 439 | two to four tiles |
| `yaml` | 2,275 | 320 | four tiles |
| `pgcard/mvcc_vis` | 2,950 | 52 | four tiles |
| `sha1` | 3,879 | 843 | four to six tiles |
| `xbus` | 4,377 | 820 | six tiles |
| `pgcard/scan_filter` | 5,444 | 363 | six to eight tiles |
| `netpol` | 5,918 | 1,634 | eight tiles |
| `sha256` | 6,377 | 1,066 | eight tiles |
| `boot` (with `sha256_core`) | 9,546 | 1,742 | 8 x 2 tiles |
| `recon` | 9,797 | 2,754 | 8 x 2 tiles |
| `sched` | 12,214 | 2,387 | 8 x 2 to 8 x 4 tiles |
| `ose` (ASIC parameters NSUB=8, KEYW=8) | 20,271 | 2,462 | 8 x 4 tiles at the limit |
| `lms` | 24,577 | 4,812 | larger than 8 x 4 tiles |
| `netcard` | 27,083 | 7,384 | larger than 8 x 4 tiles |

The largest Tiny Tapeout design is 8 x 4 tiles (1378.16 x 511.36 µm on SKY130), which costs 32 times the
tile price. The small blocks (UART, CRC32C, RTC, the event fabric) therefore fit a Tiny Tapeout run
directly; the object store engine sits at the limit; the network card and the LMS verifier need a
ChipFoundry or IHP slot, which is measured in square millimetres instead of tiles.

## Layout of this directory

| Path | Contents |
|---|---|
| `<board>/<board>.kicad_sch`, `.kicad_pcb`, `.kicad_pro` | KiCad 10 project |
| `<board>/<board>.lpf` | ECP5 pin constraints matching the schematic |
| `<board>/<board>-erc.rpt`, `<board>-drc.rpt` | check reports |
| `<board>/fab/` | Gerber and drill archive, BOM, JLCPCB BOM and CPL, KiCad position file |
| `<board>/docs/` | schematic and assembly drawings (PDF) |
| `<board>/render/` | 3D renders from KiCad |
| `lib/ks_pcie.pretty` | footprint of the Amphenol 10018783-11110TLF PCIe x1 slot, converted from the LCSC model |
| `blink.v` | first test bitstream for every board (see BRINGUP.md) |
| `gen/` | the generator: board descriptions in Python, from which schematics, layouts and constraints are built |

## Regenerating the boards

The boards are generated, not drawn by hand. `gen/boards.py` describes each board as parts and nets,
`gen/make.py` writes the schematic, the KiCad project and the LPF, and inside the KiCad container
`gen/run_board.sh` builds the layout (`gen/pcb.py`), routes it with Freerouting 2.6.0, cleans up the
result (`gen/post.py`, `gen/dangling.py`) and runs DRC; `gen/export_board.sh` writes the fabrication
files and renders, `gen/bomcheck.py` checks stock and `gen/cost.py` writes the BOMs. The ball assignments
come from the Project Trellis device database (`gen/data/ecp5_cabga381_io.json`).

## License

Apache License 2.0, as the rest of the repository.
