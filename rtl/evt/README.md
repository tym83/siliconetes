# evt_fabric

Event and interrupt fabric of the Kubernetes computer. In a software cluster a controller learns about a
change through a watch stream and a work queue. Here a watch is a hardware match line: the object store
raises it when an object of the watched kind changes, and this fabric turns it into an interrupt. The
other sources are expansion-bus descriptors (`rtl/xbus`), device-card faults (`rtl/gpu`), lease expiry
(`rtl/rtc`) and the console (`rtl/uart`).

Each source goes to one of two kinds of consumer. A hardware reconciler receives a level-triggered kick line
that stays high while the reconciler has pending events, which is the level-triggered reconcile loop of
Kubernetes controllers in hardware. The CPU complex receives a single interrupt through a PLIC-like
claim/complete interface, so firmware controllers handle the events that are not reconciled in hardware.

## Interface

| Port | Dir | Width | Meaning |
|---|---|---|---|
| `clk`, `rst` | in | 1 | clock, synchronous active-high reset |
| `src` | in | `NSRC` | event lines (level or pulse) |
| `reg_valid`, `reg_wr`, `reg_addr`, `reg_wdata` | in | 1/1/8/32 | register access from the CPU complex |
| `reg_rvalid`, `reg_rdata` | out | 1/32 | read data, one cycle after the read |
| `irq_cpu` | out | 1 | external interrupt to the CPU complex |
| `kick` | out | `NRECON` | level-triggered kick per hardware reconciler |
| `kick_ack` | in | `NRECON` | the reconciler took its events; clears their pending bits |
| `pending` | out | `NSRC` | pending bits |

Parameters: `NSRC` (16, at most 31) and `NRECON` (4, at most 7).

## Register map

| Word address | Name | Meaning |
|---|---|---|
| `0x00 + i` | `SRC_CFG[i]` | `[0]` enable, `[1]` edge (1) or level (0), `[4:2]` priority, `[10:8]` target: 0 CPU, r+1 reconciler r |
| `0x20` | `PENDING` | pending bits, read only |
| `0x21` | `THRESHOLD` | CPU priority threshold; only priority > threshold interrupts |
| `0x22` | `CLAIM` | read: claim the highest-priority pending CPU source (id = index + 1, 0 = none); write: complete id |
| `0x23` | `SOFT_SET` | write: set pending bits (software kick) |
| `0x24` | `RAW` | current source levels, read only |

## Behaviour

A gateway per source sets the pending bit on a rising edge (edge mode) or while the line is high (level
mode), but only if the source is enabled and not in service. A claim returns the highest-priority enabled
CPU source above the threshold (ties go to the lower index), clears its pending bit and marks it in service;
completing it lets a still-high level source pend again. For a reconciler source, `kick_ack` clears the
pending bits of all sources routed to that reconciler; a level source whose condition still holds pends
again on the next cycle, so the reconciler keeps being kicked until the work is done.

Suggested source map for the machine: 0-3 object store watch match lines, 4 xbus descriptor, 5 GPU fault,
6 RTC lease EXPIRED, 7 UART receive, 8-15 spare.

## Measured

From `sim/evt/run.sh` (`logs/rtl-b/evt.sim.log`): interrupt latency is 1 cycle from a source line rising to
`irq_cpu` or `kick` rising, for watch events to reconcilers, the GPU fault to the CPU and the lease expiry to
a reconciler.

Tested: disabled sources never pend; edge sources kick a reconciler until `kick_ack`; claim order by priority
(6, 3, 1); sources in service do not pend again until completion; a level source still high after completion
interrupts again; the threshold masks low priorities and the masked events arrive when the threshold drops;
a software kick through `SOFT_SET`; a one-cycle pulse on a level source is remembered until claimed.

- Verilator `-Wall` lint clean (`logs/rtl-b/evt.lint.log`).
- Yosys 0.33 generic synthesis: 1934 cells, 196 flip-flops (`logs/rtl-b/evt.yosys.log`).
- The gate-level run gives a `trace.out` identical to the RTL run (`logs/rtl-b/evt.gl.log`).

Run: `sim/evt/run.sh`.
