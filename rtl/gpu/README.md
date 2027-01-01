# gpu_card

Synthesizable model of a GPU device card for an xbus slot. The Kubernetes computer does not load a vendor
driver for it: the card's contract capability says "function class device, serves `resource.k8s.io`
v1beta1 to v1", so the firmware publishes it to workloads through Dynamic Resource Allocation (DRA) as a
ResourceSlice, and its MIG partitions become the devices that ResourceClaims allocate. Its presence,
link behaviour and faults drive the expansion bus (`rtl/xbus`) and the event fabric (`rtl/evt`).

## Identity

| Field | Value |
|---|---|
| Vendor ID | 0x10DE (NVIDIA) |
| Device ID | 0x2330 `GH100 [H100 SXM5 80GB]`, from the PCI ID Repository (https://pci-ids.ucw.cz/read/PC/10de/2330, also `pci.ids` version 2024.03.31 line 12955); parameter `DEVICE_ID`, the xbus testbench also uses 0x2331 `GH100 [H100 PCIe]` |
| Class | 0x030200 (display controller, 3D controller), revision 0xA1 |
| BAR0 | 16 MiB, 32-bit, non-prefetchable: management registers, MSI-X table at 0xF00000, PBA at 0xF01000 |
| BAR1 | 256 MiB, 32-bit, prefetchable: the memory aperture. A real H100 exposes a much larger 64-bit BAR1; the machine's system address space is 32 bits wide, so the model uses 256 MiB and backs it with eight words mirrored across the window |

Configuration space: command register (memory space and bus master enables), BAR0/BAR1 with size masks,
capabilities pointer 0x40, interrupt pin INTA. Capability list: 0x40 PCI Express capability v2 (endpoint;
link capability 32 GT/s x16, link status reports speed 5 and width 16 while the link is up), 0x60 MSI-X
(8 vectors, enable and function mask writable), 0x70 card contract: signature 0xC5, length 16, function
class 7 (device), firmware version `FW_VERSION` (0x0102), two API groups: `resource.k8s.io` v1beta1..v1
(entry 0x7420) and `metrics.k8s.io` v1beta1 (entry 0x4431). Codes are listed in `rtl/xbus/README.md`.

## Interface

| Port | Dir | Width | Meaning |
|---|---|---|---|
| `clk`, `rst` | in | 1 | clock, synchronous active-high reset |
| `prsnt_n` | out | 1 | PRSNT#, low while the card is seated |
| `h2c_sym`, `c2h_sym` | in / out | 3 | link symbols; the card echoes the host's training symbols and is up after it sees IDL |
| `req_valid/req_ready`, `req_type`, `req_wr`, `req_addr`, `req_wdata` | in/out | | requests from the host |
| `cpl_valid`, `cpl_data`, `cpl_ur` | out | 1/32/1 | completion one cycle after the request; `cpl_ur` when no BAR claims a memory address |
| `fault_irq` | out | 1 | `STATUS & IRQ_MASK` is non-zero (models the MSI-X fault vector; goes to the event fabric) |
| `xid_code` | out | 8 | current Xid-like fault code |
| `fi_valid`, `fi_op`, `fi_arg` | in | 1/3/16 | fault injection for tests |

Parameters: `DEVICE_ID`, `FW_VERSION`, `START_PRESENT` (1), `RAMP_DIV` (4 cycles per degree),
`MIG_LAT` (16 cycles).

## BAR0 registers

| Offset | Name | Access | Meaning |
|---|---|---|---|
| 0x000 | `ARCH_ID` | RO | 0x180000A1 |
| 0x004 | `MEM_SIZE_MB` | RO | 81920 (80 GiB) |
| 0x008 | `MIG_SLICES` | RO | 7 |
| 0x00C | `MIG_PROFILE` | RW | write a profile to partition: 0 no MIG, 1 7x 1g.10gb, 2 3x 2g.20gb, 3 2x 3g.40gb, 4 1x 4g.40gb, 7 1x 7g.80gb; read `{busy[31], instances[6:4], profile[2:0]}`; an unsupported profile sets `STATUS.mig_err` |
| 0x010 | `TEMP_C` | RO | temperature, idle 35 C |
| 0x014 | `ECC_SBE` | RW | corrected (single-bit) error count; a write clears it |
| 0x018 | `ECC_DBE` | RW | uncorrected (double-bit) error count; a write clears it |
| 0x01C | `XID` | RW | last fault code (48 double-bit ECC error, 79 fallen off the bus, or injected); a write clears it |
| 0x020 | `STATUS` | RO | `[0]` slowdown (>= 87 C), `[1]` shutdown (>= 92 C), `[2]` ECC storm (`ECC_SBE >= SBE_THRESH`), `[3]` double-bit error, `[4]` Xid pending, `[5]` MIG busy, `[6]` MIG error |
| 0x024 | `IRQ_MASK` | RW | which status bits raise `fault_irq`, reset 0x1F |
| 0x028 | `SBE_THRESH` | RW | ECC storm threshold, reset 64 |

## Fault injection

| `fi_op` | Fault | Effect |
|---|---|---|
| 1 | temperature ramp to `fi_arg[7:0]` C | one degree every `RAMP_DIV` cycles |
| 2 | ECC storm | `fi_arg[14:0]` corrected errors, one per cycle, then a double-bit error and Xid 48 if `fi_arg[15]` |
| 3 | Xid fault | `XID = fi_arg[7:0]` |
| 4 | fall off the bus | the link goes to electrical idle and requests are refused while presence stays asserted; Xid 79 latched |
| 5 | surprise removal | PRSNT# released |
| 6 | insertion | the card is seated again and starts cold (all registers reset) |
| 7 | link errors | ERR symbols for `fi_arg` cycles |

## Hot-plug timeline

Measured in the expansion-bus simulation (`sim/xbus/run.sh`, `logs/rtl-b/xbus.sim.log`), in cycles from the
injected event, with the default xbus parameters (8-cycle debounce, 8 training symbols, 64-cycle timeout):

| Event | +cycles |
|---|---|
| insertion of the H100 into empty slot 0 | 0 |
| presence debounced | 10 |
| Polling | 11 |
| Configuration | 20 |
| L0, link up | 29 |
| ADDED descriptor, first beat (vendor 0x10DE, device 0x2330, class 0x030200, BAR0 16 MiB, BAR1 256 MiB, capabilities 0x10 0x11 0x09, class device, `resource.k8s.io` v1beta1..v1, `metrics.k8s.io` v1beta1) | 120 |
| ADDED descriptor, last beat | 129 |
| the card falls off the bus: Recovery | 2 |
| Recovery times out, link down, REMOVED descriptor | 66 / 67 |
| reseat (cold card, presence was never lost): L0 | 18 |
| ADDED descriptor again, first beat | 109 |
| surprise removal of the H100 in slot 2: Recovery (electrical idle) | 2 |
| presence debounced low, Detect, link down | 10 / 11 |
| REMOVED descriptor | 12 |

## Measured in the card's own testbench

From `sim/gpu/run.sh` (`logs/rtl-b/gpu.sim.log`), where the testbench plays the host: the whole
configuration space and capability list, BAR sizing (0xFF000000 and 0xF0000008 read back after writing all
ones), memory decoding disabled until the command register enables it, the BAR0 registers, a MIG change to
7g.80gb that reads busy at once and one instance when read again 20 cycles later (the repartition
takes `MIG_LAT` = 16 cycles), the BAR1 aperture mirror, a temperature ramp
to 93 C (slowdown and shutdown flags, interrupt, masking), an ECC storm below and above a lowered threshold,
Xid 31, a link-error burst visible as ERR symbols, falling off the bus (electrical idle, Xid 79), surprise
removal and a cold re-insertion.

- Verilator `-Wall` lint clean (`logs/rtl-b/gpu.lint.log`).
- Yosys 0.33 generic synthesis: 2364 cells, 439 flip-flops (`logs/rtl-b/gpu.yosys.log`).
- The gate-level run gives a `trace.out` identical to the RTL run (`logs/rtl-b/gpu.gl.log`).

Run: `sim/gpu/run.sh` (the card alone) and `sim/xbus/run.sh` (the card on the bus).
