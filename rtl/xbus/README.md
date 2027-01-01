# xbus

Expansion bus of the Kubernetes computer. A card in a slot does not present itself as a vendor product that
needs a vendor driver: it presents a Kubernetes contract. Besides the usual identity (vendor, device, class,
BARs and capabilities), every card carries a card-contract capability that names its function class
(network, storage, policy, identity, observability, gitops, device) and the Kubernetes API groups and
versions it serves. Discovery reads that contract in hardware and hands the firmware a ready device
descriptor, so plugging a GPU in means "a new DRA device appeared", and plugging a network card in means
"something now serves `networking.k8s.io` and `cilium.io`".

The bus is a simplified PCIe-like slot bus. It models the protocol layers that matter to the machine
(presence, link training, configuration requests, BAR routing, surprise removal) and is not a PCIe PHY:
symbols stand in for ordered sets, and requests travel on a parallel channel instead of TLPs.

Files: `xbus.sv` (top: slots, transaction engine, BAR windows), `xbus_ltssm.sv` (per-slot presence
debouncer and link training), `devdisc.sv` (device discovery).

## Slot link

| Signal per slot | Dir (host view) | Meaning |
|---|---|---|
| `prsnt_n` | in | PRSNT#, asynchronous, active low |
| `h2c_sym`, `c2h_sym` | out / in | 3-bit symbols: 0 EI electrical idle, 1 TS1, 2 TS2, 3 IDL (L0 idle), 4 ERR (corrupted symbol) |
| `req_valid` / `req_ready` | out / in | request handshake; `req_type` (0 configuration, 1 memory), `req_wr`, `req_addr`, `req_wdata` are shared by all slots |
| `cpl_valid`, `cpl_data`, `cpl_ur` | in | completion; `cpl_ur` = unsupported request (no BAR claimed the address) |

A configuration request carries the byte address of a type-0 configuration register in `req_addr[7:0]`;
a memory request carries the absolute system address, and the card claims it by its own BAR registers, as
in PCIe. Every request, including writes, gets a completion, which keeps the engine simple.

## Top-level interface

| Port | Dir | Meaning |
|---|---|---|
| `retrain[s]` | in | software request: enter Recovery from L0 |
| `ltssm_state`, `present`, `link_up`, `n_recovery`, `n_timeout` | out | per-slot link status and counters |
| `sw_valid/sw_ready`, `sw_slot`, `sw_wr`, `sw_addr`, `sw_wdata`, `sw_rvalid` | in/out | firmware configuration port |
| `win_we`, `win_slot`, `win_bar`, `win_en`, `win_base`, `win_limit` | in | BAR window table: system addresses with `addr[31:20]` in `[base, limit]` go to (slot, BAR) |
| `mm_valid/mm_ready`, `mm_wr`, `mm_addr`, `mm_wdata`, `mm_rvalid` | in/out | memory-mapped port into the windows |
| `rsp_data`, `rsp_err` | out | completion data for `sw_rvalid` and `mm_rvalid`; `rsp_err` on timeout, link down, unsupported request or no window (data reads as all ones, like PCIe) |
| `desc_valid/desc_ready`, `desc_data`, `desc_last` | out/in | device descriptor stream |
| `desc_irq` | out | descriptor pending (level, to the event fabric) |
| `attached` | out | slots with an enumerated device |

Parameters: `NSLOT` (4), `SW` (2), `DEB` (8 cycles of presence debounce), `NTS` (8 training symbols per
step), `TO` (64-cycle training timeout), `TO_CPL` (64-cycle request timeout).

## Link training (`xbus_ltssm`)

The state machine follows the PCIe LTSSM. `Detect` (transmit EI) waits for debounced presence, then
`Polling` transmits TS1 until it has received 8 consecutive TS1 or TS2, `Configuration` transmits TS2 until
it has received 8 consecutive TS2, and `L0` transmits IDL. In L0, a received ERR, EI or TS1, or a software
retrain, moves the link to `Recovery`, which repeats the TS1 and TS2 exchange and returns to L0. A training
state that does not finish within `TO` cycles falls back to Detect and retries; losing presence forces
Detect from any state. The link counts as up in L0 and Recovery, so a short error burst does not detach the
device, while a timeout in Recovery does.

## Discovery (`devdisc`)

When a slot reaches L0 and is not attached, `devdisc` issues configuration requests: vendor and device ID
(0x00), class code (0x08), status (0x04) and, if the capability list bit is set, the capabilities pointer
(0x34); BAR0 and BAR1 sizing (read, write all ones, read back, restore); then the capability walk, at most
8 capabilities. A vendor-specific capability (ID 0x09) whose byte 3 is the signature 0xC5 is the card
contract; its next three dwords are read into the descriptor. Finally the descriptor record is emitted.
When an attached slot's link goes down, a one-beat REMOVED record is emitted. Removals are served first,
then new links, lowest slot first. A card that answers with all ones or times out while its link is up is
reported once as ENUM_FAILED.

Card-contract capability layout: dword 0 `{0xC5, length, next, 0x09}`; dword 1 `{firmware version[15:0],
API group count[7:0], function class[7:0]}`; dwords 2 and 3 hold up to four API group entries of 16 bits,
`{max version[3:0], min version[3:0], group[7:0]}`, the first entry in the low half.

Descriptor record, 32-bit beats:

| Beat | Content |
|---|---|
| 0 | `[31:28]` type (1 ADDED, 2 REMOVED, 3 ENUM_FAILED), `[27:24]` slot, `[23:20]` capability count, `[19:16]` function class, `[15:12]` API group count; REMOVED and ENUM_FAILED end here |
| 1 | `{device ID, vendor ID}` |
| 2 | `{class code, revision}` |
| 3, 4 | BAR0 and BAR1 size in bytes |
| 5, 6 | capability IDs 0-3 and 4-7, ID 0 in bits `[7:0]` |
| 7 | contract dword 1 |
| 8, 9 | API group entries 0-1 and 2-3 |

Function classes: 1 network, 2 storage, 3 policy, 4 identity, 5 observability, 6 gitops, 7 device.

API group codes: 0x01 core, 0x02 apps, 0x03 batch, 0x10 networking.k8s.io, 0x11 discovery.k8s.io,
0x12 gateway.networking.k8s.io, 0x13 cilium.io, 0x20 resource.k8s.io, 0x21 node.k8s.io,
0x22 storage.k8s.io, 0x23 snapshot.storage.k8s.io, 0x30 admissionregistration.k8s.io, 0x31 metrics.k8s.io,
0x32 certificates.k8s.io, 0x33 rbac.authorization.k8s.io, 0x34 policy, 0x35 coordination.k8s.io,
0x40 source.toolkit.fluxcd.io, 0x41 kustomize.toolkit.fluxcd.io.

Version codes: 1 v1alpha1, 2 v1alpha2, 3 v1alpha3, 4 v1beta1, 5 v1beta2, 6 v1beta3, 7 v1, 8 v2alpha1,
9 v2beta1, 0xA v2.

## Measured

From `sim/xbus/run.sh` (`logs/rtl-b/xbus.sim.log`). The testbench puts two `gpu_card` models (an H100
SXM5 in slot 0, unplugged at reset, and an H100 PCIe in slot 2), a behavioural network card (function class
network, four API groups, placeholder vendor ID 0xC5C5) in slot 1 and nothing in slot 3. Cycle offsets are
counted from the event the testbench injects.

| Event | Cycles |
|---|---|
| card inserted -> presence debounced | 10 |
| -> Polling / Configuration / L0 | 11 / 20 / 29 |
| -> first descriptor beat (ADDED) | 120 |
| -> last descriptor beat | 129 |
| discovery, L0 -> first beat (18 configuration requests for the GPU) | 91 |
| surprise removal (PRSNT# released) -> REMOVED | 12 |
| card falls off the bus (EI, presence kept) -> Recovery timeout -> REMOVED | 67 |
| 10-cycle ERR burst -> Recovery -> back in L0, device stays attached | 28 |
| software retrain, Recovery duration | 18 |
| 200-cycle ERR burst -> REMOVED / card trained and ADDED again | 67 / 309 |

Also tested: firmware BAR assignment through the configuration port, window routing of memory reads and
writes to BAR0 registers and the BAR1 aperture, an address outside all windows and a window onto a card that
claims no memory (both return all ones with `rsp_err`), a configuration read of the empty slot, and the
network card pulled and inserted again.

- Verilator `-Wall` lint clean (`logs/rtl-b/xbus.lint.log`).
- Yosys 0.33 generic synthesis of `xbus` with 4 slots: 4469 cells, 820 flip-flops
  (`logs/rtl-b/xbus.yosys.log`).
- The gate-level run (xbus as a netlist, the card models as RTL) gives a `trace.out` identical to the RTL
  run (`logs/rtl-b/xbus.gl.log`).

Trace line types in `sim/xbus/trace.out`: `L` slot state (0 Detect, 1 Polling, 2 Configuration, 3 L0,
4 Recovery), `P` presence, `U` link up, `F` injected fault, `D` descriptor (beats, then cycles from the
injected event to the first and the last beat), `C` and `M` configuration and memory reads, `S` link and
attach masks, `R` Recovery count, `I` GPU fault interrupt.

Run: `sim/xbus/run.sh`.
