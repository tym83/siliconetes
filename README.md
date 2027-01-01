# siliconetes

Siliconetes is a research project that designs a Kubernetes computer: a machine whose
storage, watch fabric, reconcile engines, scheduler and expansion bus are hardware blocks,
and which accepts manifests and git repositories as its input.

The hardware blocks are written in synthesizable SystemVerilog and simulated
cycle-accurately with Verilator. The emulator runs the Verilated RTL of the object store
engine behind an etcd v3 host interface, so an unmodified kube-apiserver uses the chip
as its only storage. Nodes that run pods are attached worker machines with real kubelets.

## Status

- The object store engine (`rtl/ose`) implements etcd semantics in RTL: hash index,
  MVCC version chains, a 64-bit revision counter, optimistic concurrency, prefix scans,
  watch fan-out and compaction.
- A kind cluster on Kubernetes v1.38.0 boots with the emulated chip as its etcd
  (`logs/emu/milestone1-kubectl.log`).
- Platform blocks are in RTL with their testbenches: SHA-1/SHA-256, YAML lexer,
  reconciler, scheduler core, network card, NetworkPolicy engine, expansion bus with
  link training and device discovery, GPU card model, event fabric, boot controller,
  UART and RTC.
- Conformance runs, gate-level netlists, layouts and the board package are in progress.

## Layout

| Path | Contents |
|---|---|
| `rtl/` | SystemVerilog blocks, one directory per block; `rtl/CONVENTIONS.md` |
| `sim/` | Testbenches, vectors and run scripts |
| `emu/chip` | C API over the Verilated object store engine |
| `pkg/chip`, `pkg/store`, `pkg/hostif` | Go binding, firmware store, etcd v3 host interface |
| `cmd/siliconetes` | Emulator binary |
| `hack/stand` | Stand scripts: KVM guest, kind cluster on the chip |
| `eda/` | Yosys, OpenROAD and ngspice flows |
| `docs/`, `prior-art.md` | Research notes (Russian) |
| `logs/` | Recorded runs that back every claim |

## Running the emulator

```sh
make -C emu/chip
GOFLAGS=-mod=mod go build -o bin/siliconetes ./cmd/siliconetes
bin/siliconetes --listen 127.0.0.1:2379 --journal /tmp/nvm.journal
go run ./hack/smoke 127.0.0.1:2379
```

`hack/stand/chip-up.sh` creates a kind cluster whose kube-apiserver points at the chip.

## License

Apache License 2.0, see [LICENSE](LICENSE).
