# PostgreSQL card demo

The PostgreSQL expansion card keeps tables in PostgreSQL heap pages and runs
every sequential scan through the Verilated `scan_filter` and `mvcc_vis`
blocks (`rtl/pgcard`). The firmware `cmd/siliconetes-pgcard` speaks the
PostgreSQL wire protocol and serves `Postgres` objects of group
`siliconetes.dev`.

| Script | What it does |
|---|---|
| `rtl-check.sh` | vectors, lint, simulation and Yosys for `crc32c`, `mvcc_vis`, `scan_filter`; logs in `logs/pg/` |
| `mvcc-demo.sh HOST PORT [USER DB]` | two psql sessions: B sees the old row until A commits; card cycles per scan |
| `regress/regress.sh HOST PORT OUTDIR` | subset of `src/test/regress` at REL_19_0, compared per statement |
| `pageinspect-check.sh HOST PORT PSQL...` | the same statements on the card and on PostgreSQL 19, both pages decoded by pageinspect |
| `install.sh`, `run.sh`, `record.sh`, `uninstall.sh` | stand guest: CRD, controller, recorded demo |
| `manifests/` | `Postgres` CRD, RBAC for an in-cluster controller, example object |

Local run without Kubernetes:

```sh
make -C emu/pgcard
(cd cmd/siliconetes-pgcard && GOFLAGS=-mod=mod go build -o ../../bin/siliconetes-pgcard .)
bin/siliconetes-pgcard serve --listen 127.0.0.1:55432 --data-dir /tmp/pgcard
psql -h 127.0.0.1 -p 55432 -U postgres -c 'SET siliconetes.scan_notice = on' -c 'SELECT 1'
hack/pg-demo/mvcc-demo.sh 127.0.0.1 55432
```

With `--kubeconfig` the firmware watches `Postgres` objects, starts one
instance per object on the next free port from `--first-port`, creates its
users and databases, writes passwords into the Secret `<name>-credentials`
and reports host, port and phase in status.
