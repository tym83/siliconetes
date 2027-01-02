# Valkey card demo

The Valkey expansion card keeps the keyspace index in RTL: every key lookup,
insert, delete, integer increment, expiry check and SCAN step runs on the
Verilated `kv_probe` engine, and `CLUSTER KEYSLOT` runs on the Verilated
`crc16_slot` block (`rtl/kvcard`). The functional device model
`cmd/siliconetes-kvcard` speaks RESP2 and RESP3 to valkey-cli, redis-cli,
valkey-benchmark and go-redis, and serves `Valkey` objects of group
`siliconetes.dev`.

| Script | What it does |
|---|---|
| `rtl-check.sh` | vectors, lint, simulation and Yosys for `crc16_slot` and `kv_probe`; logs in `logs/kvcard/` |
| `tests.sh` | Go tests of `pkg/kvcard` and `cmd/siliconetes-kvcard`; with `VALKEY_ADDR` also the differential run against a real Valkey server |
| `local-demo.sh [PORT [REF_PORT]]` | the card without Kubernetes, driven by valkey-cli, redis-cli and valkey-benchmark; transcript on stdout |
| `install.sh`, `run.sh`, `record.sh`, `uninstall.sh` | stand guest: CRD, controller, recorded demo with English captions |
| `manifests/` | `Valkey` CRD, RBAC for an in-cluster controller, example object |

Local run without Kubernetes:

```sh
make -C emu/kvcard
(cd cmd/siliconetes-kvcard && GOFLAGS=-mod=mod go build -o ../../bin/siliconetes-kvcard .)
bin/siliconetes-kvcard serve --listen 127.0.0.1:16379 --trace
valkey-cli -p 16379 set greeting hello
valkey-cli -p 16379 info siliconetes
```

With `--kubeconfig` the model watches `Valkey` objects, powers on one card
instance per object on the next free port from `--first-port`, writes the
password into the Secret `<name>-auth` when `spec.authEnabled` is true and
reports host, port and phase in status.
