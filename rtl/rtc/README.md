# rtc

Real-time clock with a lease-expiry comparator table. In a Kubernetes cluster, leases time out in software:
the node lifecycle controller notices that a node has stopped renewing its `coordination.k8s.io` Lease, and a
leader-election lock expires when its holder stops renewing it. In this machine the clock itself holds the
expiry times, compares them with the current time on every cycle and emits an EXPIRED event when a lease
runs out. The event goes to the event fabric (`rtl/evt`), which kicks the reconciler that owns the lease.

The clock counts sub-second ticks, one every `SUB_DIV` cycles, and seconds, one every `SUB_PER_SEC` ticks.
The defaults (4 cycles per tick, 16 ticks per second) keep simulation short; a 50 MHz machine would use
`SUB_DIV = 50000` and `SUB_PER_SEC = 1000` for millisecond ticks.

## Interface

| Port | Dir | Width | Meaning |
|---|---|---|---|
| `clk`, `rst` | in | 1 | clock, synchronous active-high reset |
| `set_valid`, `set_sec`, `set_sub` | in | 1/32/`SUBW` | load the current time |
| `now_sec`, `now_sub` | out | 32/`SUBW` | current time |
| `tick_sub`, `tick_sec` | out | 1 | one-cycle pulse per sub-second tick and per second |
| `ls_we`, `ls_idx`, `ls_arm` | in | 1/`IDXW`/1 | table write: arm or renew (`ls_arm=1`) or cancel (`ls_arm=0`) entry `ls_idx` |
| `ls_id`, `ls_exp_sec`, `ls_exp_sub` | in | `IDW`/32/`SUBW` | lease id and expiry time of that entry |
| `lease_armed` | out | `NLEASE` | which entries are armed |
| `exp_valid` / `exp_ready` | out / in | 1 | EXPIRED event stream |
| `exp_idx`, `exp_id`, `exp_sec`, `exp_sub` | out | | entry, lease id and the time of detection |

Parameters: `SUB_DIV`, `SUB_PER_SEC`, `SUBW`, `NLEASE` (4), `IDXW`, `IDW` (16).

## Operation

All entries are compared in parallel with `{now_sec, now_sub}`. When the output register is free, the
lowest-index expired entry is copied into it and disarmed in the same cycle, so each lease fires exactly
once. A renewal is an ordinary table write with a later expiry; a write in the same cycle as the disarm
wins, so a renewal re-arms the entry. A lease whose expiry is already in the past fires at once.

## Measured

From `sim/rtc/run.sh` (`logs/rtl-b/rtc.sim.log`); "latency" is the number of cycles between the cycle in
which the clock reaches the expiry time and the EXPIRED event being visible.

- A single expiry is reported with a latency of 1 cycle.
- Two leases that expire at the same time come out lowest index first; the second follows as soon as the
  first is taken (3 cycles after the expiry, of which 2 are the testbench's pop handshake).
- Tested: time counting and rollover of sub-second ticks into seconds, setting the time, two node heartbeat
  leases and a scheduler lock, a renewal before expiry (the lease fires at the new time), a cancelled lease
  (never fires), simultaneous expiry and an expiry in the past.
- Verilator `-Wall` lint clean (`logs/rtl-b/rtc.lint.log`).
- Yosys 0.33 generic synthesis: 1339 cells, 307 flip-flops (`logs/rtl-b/rtc.yosys.log`).
- The gate-level run gives a `trace.out` identical to the RTL run (`logs/rtl-b/rtc.gl.log`).

Run: `sim/rtc/run.sh`.
