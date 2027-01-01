# sched_core: hardware pod scheduler

`sched_core.sv` picks a node for one pod: filter, score, select, in the spirit of
kube-scheduler with the NodeResourcesFit plugin and the LeastAllocated strategy.
Firmware keeps the node table in sync with Node objects through a single-entry
write port, so a GPU hot-plug or a cordon rewrites one entry.

## Node table (N entries, default 16)

| Field | Width | Meaning |
|---|---|---|
| cpu free | 20 | allocatable minus requested, millicores |
| memory free | 20 | allocatable minus requested, MiB |
| GPUs free | 8 | free devices |
| cpu recip, memory recip | 20 each | `floor(100 * 2^16 / allocatable)`, computed by firmware |
| labels | 32 | label bitmask (firmware maps each `key=value` used by selectors to a bit) |
| taints | 16 | NoSchedule/NoExecute taint bitmask |
| ready | 1 | Ready condition |
| unschedulable | 1 | `spec.unschedulable` (cordon) |

## Algorithm

Filter: `cpu_free >= req_cpu`, `mem_free >= req_mem`, `gpu_free >= req_gpu`,
`(labels & req_labels) == req_labels`, `(taints & ~req_tols) == 0`, ready,
not unschedulable.

Score (integer, 0..100):

```
s_cpu = min(100, ((cpu_free - req_cpu) * cpu_recip) >> 16)
s_mem = min(100, ((mem_free - req_mem) * mem_recip) >> 16)
score = (s_cpu + s_mem) >> 1
```

This is kube-scheduler's LeastAllocated score
`(allocatable - requested) * 100 / allocatable` per resource, with cpu and memory
weight 1, where the division by the allocatable capacity is replaced by a
multiplication with a reciprocal that firmware computes when it writes the
entry. The datapath has two multipliers and no divider. Results can differ from
kube-scheduler by one point of rounding.

Select: the highest score wins; on equal scores the lowest node index wins
(kube-scheduler picks at random among equal nodes; hardware needs a
deterministic rule).

With `req_assume = 1`, the chosen node's free cpu, memory and GPUs are reduced
by the request in the cycle the result appears, like the assume step of
kube-scheduler.

## Interface

| Port | Dir | Width | Meaning |
|---|---|---|---|
| `wr_en` / `wr_ready` | in / out | 1 | node write handshake (`wr_ready` low during a scan) |
| `wr_idx` | in | log2 N | node index |
| `wr_cpu_free`, `wr_mem_free`, `wr_gpu_free`, `wr_cpu_recip`, `wr_mem_recip`, `wr_labels`, `wr_taints`, `wr_node_ready`, `wr_node_unsched` | in | see table | entry fields |
| `req_valid` / `req_ready` | in / out | 1 | pod request handshake |
| `req_cpu`, `req_mem`, `req_gpu` | in | 20, 20, 8 | resource requests |
| `req_labels` | in | 32 | required labels (nodeSelector) |
| `req_tols` | in | 16 | tolerated taints |
| `req_assume` | in | 1 | reserve the resources on the chosen node |
| `res_valid` / `res_ready` | out / in | 1 | result handshake |
| `res_none` | out | 1 | no feasible node (NONE) |
| `res_node` | out | log2 N | chosen node |
| `res_score` | out | 7 | its score |
| `res_cycles` | out | 16 | cycles from request accept to result |

## State machine and pipeline

```
IDLE --req accepted--> SCAN: stage 1 filters and scores node idx (idx 0..N-1, one per cycle),
                             stage 2 compares with the running best
SCAN --last node leaves stage 2--> RESULT (assume write-back happens on this edge)
RESULT --res_ready--> IDLE
```

## Measured

Reference model `sim/sched/sched_ref.py` (same integer formulas) generates 1200
random pods over random node tables: full reloads, tables of identical nodes to
exercise the tie-break, single-entry updates (GPU count, Ready, cordon), pods
with GPU, label and toleration requirements, and `assume` in half of the pods.

| Item | Value (N = 16) | Log |
|---|---|---|
| Testbench | PASS, 1200 pods, 2060 node writes | `logs/rtl-a2/sched.sim.log` |
| Model and RTL agree | 1200 of 1200 (710 placed, 490 NONE) | `logs/rtl-a2/sched.model.log` |
| Latency per pod | 17 cycles (N + 1) | `logs/rtl-a2/sched.sim.log` |
| Verilator `-Wall` lint | clean | `logs/rtl-a2/sched.lint.log` |
| Gate-level run (Yosys netlist, Icarus) | PASS, trace.out identical to RTL (1200 lines) | `logs/rtl-a2/sched.gatesim.log` |
| Yosys generic synthesis | 13059 cells, 2387 flip-flops | `logs/rtl-a2/sched.yosys.log` |

Run: `sim/sched/run.sh`; then `python3 sim/sched/sched_ref.py --check sim/sched/trace.out`.
