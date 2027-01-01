# reconciler: generic reconcile engine

`reconciler.sv` compares a desired-state table with an observed-state table and
emits the actions that move the cluster towards the desired state. It is the
hardware form of a controller's reconcile loop: level-triggered, deterministic
and idempotent. Firmware writes the tables from the object store (desired) and
from status reports (observed); the event fabric kicks the engine whenever a
watch event arrives.

Each table holds `N` entries (default 16) of: valid bit, 32-bit object key hash,
32-bit spec hash, replica count (`RW` bits, default 16).

## Interface

| Port | Dir | Width | Meaning |
|---|---|---|---|
| `clk`, `rst` | in | 1 | clock, synchronous active-high reset |
| `wr_en` / `wr_ready` | in / out | 1 | table write handshake; `wr_ready` is low during a pass |
| `wr_tbl` | in | 1 | 0 desired, 1 observed |
| `wr_idx` | in | log2 N | entry index |
| `wr_vld` | in | 1 | 0 clears the entry |
| `wr_key`, `wr_spec` | in | 32 | object key hash, spec hash |
| `wr_rep` | in | RW | replica count |
| `kick` | in | 1 | start a pass (kicks during a pass are coalesced into one more pass) |
| `busy` | out | 1 | a pass is running |
| `act_valid` / `act_ready` | out / in | 1 | action stream handshake |
| `act_op` | out | 3 | 1 CREATE, 2 UPDATE, 3 SCALE, 4 DELETE |
| `act_key` | out | 32 | object key hash |
| `act_spec` | out | 32 | desired spec hash (observed spec hash for DELETE) |
| `act_arg` | out | 32 | CREATE: replicas; SCALE: signed delta (desired minus observed); otherwise 0 |
| `done` | out | 1 | one-cycle pulse at the end of a pass |
| `pass_actions`, `pass_cycles` | out | 16 | actions and cycles of the last pass |

## Order of actions

1. Desired entries by ascending index. If the key is absent from observed, the
   engine emits CREATE. If the spec hash differs, it emits UPDATE. If the replica
   count differs, it emits SCALE with the signed delta. An entry that differs in
   both emits UPDATE and then SCALE.
2. Observed entries by ascending index. An entry whose key is absent from desired
   gets DELETE.

Key lookup is associative (N parallel comparators per direction). Keys are
expected to be unique within a table; on duplicates the lowest index wins.
The engine never changes its own tables, so a pass over converged tables emits
nothing, and a kick without new observations re-emits the same actions
(level-triggered semantics).

## State machine

```
IDLE --kick or pending kick--> DESIRED (idx 0..N-1, one entry per cycle;
                                        an UPDATE+SCALE entry stays one more cycle;
                                        a full action slot stalls)
DESIRED --idx N-1 done--> OBSERVED (idx 0..N-1, DELETE candidates)
OBSERVED --idx N-1 done--> DONE (waits until the last action is taken, pulses done)
DONE --> IDLE (starts again at once if a kick arrived during the pass)
```

## Measured

Testbench `sim/recon/tb_reconciler.sv`, stimulus and reference model
`sim/recon/gen_vectors.py` (87 kicks: empty tables, fresh creation, convergence,
coalesced double kicks, spec drift, manual scale, deleted and orphaned objects,
UPDATE+SCALE on one entry, 40 random drift rounds where the testbench applies the
actions to observed and checks that the next pass is empty; action back-pressure
in every second kick).

| Item | Value (N = 16) | Log |
|---|---|---|
| Testbench | PASS, 87 kicks | `logs/rtl-a2/recon.sim.log` |
| Pass over converged tables | 33 cycles (2N + 1) | `logs/rtl-a2/recon.sim.log` |
| Longest kick-to-done, no back-pressure | 37 cycles | `logs/rtl-a2/recon.sim.log` |
| Verilator `-Wall` lint | clean | `logs/rtl-a2/recon.lint.log` |
| Gate-level run (Yosys netlist, Icarus) | PASS, trace.out identical to RTL (202 lines) | `logs/rtl-a2/recon.gatesim.log` |
| Yosys generic synthesis | 8622 cells, 2754 flip-flops | `logs/rtl-a2/recon.yosys.log` |

Run: `sim/recon/run.sh` (any working directory).
