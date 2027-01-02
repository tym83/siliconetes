# The kube-silicon virtual machine

The emulator of the Kubernetes computer is a full-system virtual machine. It runs on a new board
type, `kube-silicon`, in our QEMU fork [tym83/qemu-siliconetes](https://github.com/tym83/qemu-siliconetes)
(QEMU v11.2.0 plus `hw/riscv/kube_silicon.c`; nothing is sent upstream). The guest has no operating
system and no kernel image: one RV32 core without an MMU runs only the firmware in the boot ROM.
The units of the chip and the expansion cards are PCI devices of the VM, and each of them is served
by a separate Go process over vfio-user, so the Go models and the Verilated RTL of this repository
run behind the device registers.

This document describes the board, the firmware, the device framework, the register conventions,
the PCI IDs and how a unit is added. Section 13 of `design.ru.md` explains why the emulator is built
this way.

## Build and run

| Part | Where | Build |
|---|---|---|
| Board | `tym83/qemu-siliconetes`, `hw/riscv/kube_silicon.c` | `../configure --target-list=riscv32-softmmu && make qemu-system-riscv32` |
| Boot ROM firmware | `qemu/firmware/` (C and a little assembly) | `make` with `riscv64-unknown-elf-gcc` (`-march=rv32imac_zicsr -mabi=ilp32`, no libc) |
| Image signer | `cmd/ks-image` | `go build`; needs `emu/boot/libboot.a` and `emu/chip/libchip.a` |
| Boot controller unit | `cmd/ks-vfu-boot` | `go build`; Verilated `boot_ctrl` (SIG=1) |
| Object store unit | `cmd/ks-vfu-ose` | `go build`; Verilated `ose_top` |
| GPU card | `cmd/ks-vfu-gpu` | `go build`; Verilated expansion slot (`emu/dev/libdev.a`) |
| Device framework | `pkg/vfu` | pure Go, no cgo |

The scripts in `qemu/scripts/` start a VM with its unit servers and keep every artifact of one run
in `$KS_RUN/<name>` (sockets, serial console, QMP socket, server logs):

```sh
qemu/scripts/keys.sh                 # sign firmware + qemu/images/bundle.yaml into $KS_RUN/keys/image.nvm
qemu/scripts/vm.sh demo --keep       # boot; prints "result: serving" or "result: halted"
qemu/scripts/qmp.py $KS_RUN/demo/qmp.sock hmp "info pci"
qemu/scripts/vm-stop.sh demo
```

`vm.sh` options model the computer without one of its parts: `--no-ose` (no object store unit),
`--no-boot` (no boot controller), `--no-nvm` (no NVM), `--blank-fused-off` (the blank-boot fuse is
blown), `--image F` (another NVM image, for example the tampered one), `--journal F` (persistent
NVM object log). `qemu/scripts/pack.sh` packs the runtime for a host without build tools.

## The board

```
0x00010000  boot ROM           64 KiB   -bios firmware.bin; the reset vector
0x02000000  ACLINT SWI+MTIMER  64 KiB   10 MHz clock source (mtime at 0x0200bff8)
0x03000000  PCIe PIO           64 KiB
0x08000000  on-chip SRAM      256 KiB   firmware data and stack
0x0c000000  PLIC                        one context: M-mode of hart 0
0x10000000  UART0 (16550)       4 KiB   console
0x10001000  RTC (goldfish)      4 KiB
0x30000000  PCIe ECAM         256 MiB   generic ECAM host bridge (gpex)
0x40000000  PCIe MMIO           1 GiB   units from 0x40000000, slot N window at 0x60000000 + N * 64 MiB
0x80000000  DRAM window        -m size  default 64 MiB
```

PLIC sources: 10 UART0, 11 RTC, 32 to 35 PCIe INTA to INTD. The core is `rv32` with `mmu=false`;
`-kernel` is refused, and the board exits with an error without `-bios`. Four hot-plug capable root
ports `ks-slot0` to `ks-slot3` sit at 00:10.0 to 00:13.0 (machine property `slots`, at most 8).
Units are attached on `pcie.0`, where QEMU presents an endpoint as a root-complex integrated
endpoint; cards are attached to a slot:

```sh
qemu-system-riscv32 -M kube-silicon -bios firmware.bin -display none -serial file:serial.log \
  -qmp unix:qmp.sock,server=on,wait=off \
  -device '{"driver":"vfio-user-pci","id":"boot","bus":"pcie.0","addr":"0x1","socket":{"path":"boot.sock","type":"unix"}}' \
  -device '{"driver":"vfio-user-pci","id":"ose","bus":"pcie.0","addr":"0x2","socket":{"path":"ose.sock","type":"unix"}}'
# later, over QMP:
{"execute":"device_add","arguments":{"driver":"vfio-user-pci","id":"gpu0","bus":"ks-slot0","socket":{"path":"gpu0.sock","type":"unix"}}}
{"execute":"device_del","arguments":{"id":"gpu0"}}
```

## The firmware

The boot ROM (`qemu/firmware/`) does what section 2.2 of the design leaves to the boot core, and
nothing else:

1. It prints the banner and enumerates PCIe through ECAM: it sizes and assigns the BARs of the
   units on bus 0, gives every root port a bus number and a 64 MiB memory window, and lists the
   units by vendor and device ID.
2. It writes `CMD=POWER_ON` to the boot controller. The Verilated `boot_ctrl` runs BIST, MEASURE
   (SHA-256 of firmware and bundle) and the LMS signature check, and stops when it requests the
   object log replay. The firmware forwards the sequencer's console bytes to the UART, so the
   console lines `KS BOOT`, `BIST OK`, `SIG OK`, `REPLAY OK`, `SERVING` or `HALT E<n>` are the
   ones the RTL prints.
3. After the signature has been verified, it reads the manifest from the signed bundle through the
   NVM window of the boot controller and writes each `spec.units.<unit>.cfgN` value into
   configuration register N of that unit.
4. It relays the replay: `CMD=REPLAY` to the object store unit, then `CMD=REPLAY_DONE` with the
   replay's RTL cycle count and error flag to the boot controller, which finishes the sequence in
   RTL. On the chip `boot_ctrl` drives this handshake by wire and releases the core afterwards;
   in the VM the devices are separate processes, so the firmware carries the two signals. The RTL
   sequencer itself is unchanged.
5. On `SERVING` it sets `CTRL.ENABLE` in every unit, arms native hot-plug on the slots, enables
   the PLIC sources of the root ports and waits in `wfi`. On a halt it prints the cause and stays
   halted with every unit disabled.

Hot-plug follows the PCIe native protocol. On presence detect change with a card present, the
firmware powers the slot on, enumerates the card in the slot's window and prints its IDs, its
BARs, the GPU identity registers and the hot-plug phases the card reports in its contract window.
The attention button toggles the slot: QEMU presses it together with presence detect on
`device_add` (the slot is off, the press means insertion) and alone on `device_del` (the slot is
on, the press means removal), and the firmware then powers the slot off, after which QEMU removes
the device. The units react to cards themselves; the firmware only logs.

Halt codes: E1 to E8 come from `boot_ctrl` (`rtl/boot/README.md`; E8 is `SIG BAD`). E0 is printed
by the firmware alone when no boot controller is on the bus, since then nothing can be measured.

### Manifest format

The bundle is YAML. The firmware understands a fixed subset: `spec.kubernetes` is printed, and
under `spec.units` each unit name (`boot`, `ose`, `evt`, `api`, `admission`, `reconcile`,
`scheduler`, `sha`) holds `cfgN: value` lines (N from 0 to 31, decimal or `0x` hex):

```yaml
spec:
  kubernetes: v1.38.0
  units:
    ose:
      cfg0: 18   # log2Buckets
```

A unit named in the manifest but absent from the bus is reported and skipped. The meaning of the
registers belongs to each unit, so the manifest format can change from release to release without
changing the firmware's parser.

## Timing

QEMU does not model cycles. Every number in the logs carries one of two labels. `[rtl cycles]`
comes from a Verilated model: the boot steps and the LMS check from `boot_ctrl`, the replay and
the per-operation statistics from `ose_top`, the hot-plug phases from the expansion slot.
`[vm time, functional]` is time inside the VM (the 10 MHz `mtime`); it shows that the sequence is
right, not how long the chip takes. Units without RTL report zero cycles and clear `CAPS.RTL`.

## Device framework: pkg/vfu

`pkg/vfu` is a vfio-user server written in Go without cgo. It implements the protocol as the QEMU
client speaks it (`hw/vfio-user/protocol.h` in v11.2.0): version and capability negotiation,
device, region and IRQ information, region read and write (posted writes without a reply included),
DMA map and unmap (accepted; the devices do not touch guest memory), interrupt eventfds (kept, so
INTx can be raised later) and reset. It emulates the configuration space: a type-0 header, 32-bit
memory BARs that size themselves, and a PCI Express capability (version 2, endpoint), which QEMU
turns into a root-complex integrated endpoint on `pcie.0`.

We chose a Go implementation over binding libvfio-user through cgo. The protocol part that QEMU
uses is small (about 600 lines), the device models are Go already, and a pure-Go server keeps the
build to `go build` with no C library to build, package and load in the stand guest or the
KubeVirt VM. Every server also keeps full control over the connection lifecycle, which the hot-plug
model needs: a connection is an insertion and its end is a removal.

A server serves one device on one UNIX socket and one connection at a time; a new connection after
the previous one closed is a new attachment. A device implements:

```go
type Device interface {
	Info() vfu.Info                        // IDs, class, BAR sizes, PCIe link
	Read(bar int, off uint64, p []byte)    // guest reads, in order
	Write(bar int, off uint64, p []byte)
}
// optional: Attach()/Detach() on connect/disconnect (card inserted/removed), Reset()
```

### PCI IDs

| Vendor:device | Class | Part | Server |
|---|---|---|---|
| 4b53:0001 | 088000 | boot controller (boot_ctrl + lms_verify RTL) | `cmd/ks-vfu-boot` |
| 4b53:0002 | 088000 | object store engine (pkg/store + ose_top RTL) | `cmd/ks-vfu-ose` |
| 4b53:0003 | 088000 | watch fabric | reserved |
| 4b53:0004 | 088000 | API frontend | reserved |
| 4b53:0005 | 088000 | admission and RBAC | reserved |
| 4b53:0006 | 088000 | reconcile engine | reserved |
| 4b53:0007 | 088000 | scheduler | reserved |
| 4b53:0008 | 088000 | SHA-1, SHA-256 and YAML lexer | reserved |
| 10de:2330 | 030200 | GPU card (identity reported by the gpu_card RTL) | `cmd/ks-vfu-gpu` |

0x4b53 ("KS") is not registered with PCI-SIG and is used only inside the emulator. Units sit at
00:01.0 upwards in ID order; the firmware finds them by ID, not by address.

### Common unit register block

Every unit has a 4 KiB BAR0 that starts with the same block (`vfu.Unit` implements it; registers are
32-bit, little endian):

| Offset | Name | Access | Meaning |
|---|---|---|---|
| 0x000 | MAGIC | RO | `0x3155534b` ("KSU1") |
| 0x004 | UNIT | RO | device ID [31:16], model version [15:0] |
| 0x008 | CAPS | RO | bit 0 cycle registers are RTL cycles, bit 1 BAR1 is a window |
| 0x00c | CTRL | RW | bit 0 ENABLE (the unit starts serving) |
| 0x010 | STATUS | RO | bit 0 ENABLED, bit 1 BUSY, bit 2 DONE, bit 3 ERROR |
| 0x014 | ERR | RO | unit error code of the last command |
| 0x018, 0x01c | CYC_LO, CYC_HI | RO | RTL cycles of the last command |
| 0x020 | CMD | WO | starts a unit command; BUSY until it finishes |
| 0x024 to 0x030 | ARG0 to ARG3 | RW | command arguments |
| 0x034 to 0x03c | RES0 to RES2 | RO | command results |
| 0x040 | LOG | RO | next byte of the unit's console stream, bit 8 valid |
| 0x044, 0x048 | TCYC_LO, TCYC_HI | RO | RTL cycles since power-on |
| 0x100 to 0x17c | CFG0 to CFG31 | RW | configuration from the manifest |
| 0x200 and up | | | unit-specific |

Commands run asynchronously in the server, so the guest polls `STATUS.BUSY` and never blocks the
vfio-user channel.

Boot controller (0x0001): `CMD` 1 POWER_ON, 2 REPLAY_DONE (`ARG0`/`ARG1` replay cycles, `ARG2`
error). 0x200 STATE (0 running, 1 replay requested, 2 serving, 3 halted), 0x204 STEP, 0x208
BOOT_ERR, 0x20c SIG_ERR, 0x210 SIG_BLOCKS, 0x214 BLANK, 0x218 NSTEPS, 0x220 to 0x23c DIGEST,
0x240 STEP_SEL (write an index, then read 0x244 STEP_ID and 0x248/0x24c the cycle of entry), 0x250
NVM present, 0x254 firmware words, 0x258 bundle words. BAR1 (256 KiB) is a read-only window onto
the NVM image.

Object store engine (0x0002): `CMD` 1 REPLAY (`ARG0` bit 0 blank machine; `RES0` revision, `RES1`
OSE commands spent). CFG0 to CFG5: log2Buckets, log2Dirs, log2Slots, log2Ring, SRAM latency, DRAM
latency (zero keeps the defaults of `cmd/siliconetes`). 0x200/0x204 current revision, 0x208 OSE
commands, 0x20c keys in use. When enabled, the server opens its test port: the etcd v3 bridge
(`-listen`, default 127.0.0.1:23790) and RTL statistics (`-stats`, default 127.0.0.1:23791/stats).
The bridge is a test port of the emulator for the storage smoke test, not a path of the machine.

### Card contract window

An expansion card exposes a window at BAR0 + 0x1000: 0x000 magic `0x3143534b` ("KSC1"), 0x004 the
card's function class, 0x008 the number of hot-plug phases, and from 0x100 one 64-byte record per
phase: 48 bytes of name, then the absolute RTL cycle (0x30/0x34) and the cycles since the
insertion (0x38). The GPU card fills it from the Verilated slot when it is inserted; its BAR0 also
serves the gpu_card identity and telemetry registers at the offsets of `pkg/devcard`.

## Adding a unit

1. Give the unit a device ID from the table (or the next free one) and keep `ClassUnit`.
2. Write `cmd/ks-vfu-<unit>/main.go` around a `vfu.Unit`: `Command` for the unit's commands,
   `Enable` for starting service, `ReadReg`/`WriteReg` for registers at 0x200 and up, `Attach`/
   `Detach` if the unit must notice the VM. Set `CapRTL` only if the cycle registers come from RTL.

   ```go
   u := &vfu.Unit{ID: vfu.DevScheduler, Version: 1, Caps: 0, Log: log.Printf, Ops: vfu.UnitOps{
   	Command: func(cmd uint32, args [4]uint32, cfg [32]uint32) vfu.Result { ... },
   	Enable:  func(cfg [32]uint32) error { ... },
   }}
   s := &vfu.Server{Path: *sock, Dev: u, Log: log.Printf}
   log.Fatal(s.Serve())
   ```
3. Document its CFG registers and add them to `qemu/images/bundle.yaml` under `spec.units.<name>`.
4. Attach it with `-device vfio-user-pci,bus=pcie.0,addr=<next>,socket=...` (extend
   `qemu/scripts/vm.sh`). The firmware already enumerates it, applies its manifest section and
   enables it on SERVING; it needs a change only if the boot sequence must wait for the unit.

A card is a `vfu.Device` with an `Attacher`; it should fill the contract window so the firmware can
log its hot-plug phases.

## Milestone logs

| Log | What it shows |
|---|---|
| `logs/qemu/q1-machine.log` | the fork commit, machine list, `-kernel` refused, firmware banner, `info qtree`, `info pci` |
| `logs/qemu/q2-boot-scenarios.log` | valid signed boot to SERVING with RTL cycles, power cycle, tampered bundle E8, no object store E6, no NVM E2, blank boot, no boot controller |
| `logs/qemu/q3-object-store.log` | storage smoke test through the object store unit of the running VM, RTL statistics, object log replay after a power cycle |
| `logs/qemu/q4-gpu-hotplug.log` | QMP `device_add` and `device_del` of the GPU card, firmware hot-plug log, RTL hot-plug and removal phases |
| `logs/qemu/q5-stand-pod.log` | Q2 to Q4 inside the stand pod `tenant-silicon/silicon-stand` (unprivileged pod, QEMU/KVM Linux guest) |
| `logs/qemu/q5-kubevirt.log` | Q2 to Q4 inside a KubeVirt VirtualMachine (containerDisk and emptyDisk, 4 vCPU, 6 GiB) in `tenant-silicon` |
| `logs/qemu/vfu-unit-test.log` | the `pkg/vfu` protocol test |
