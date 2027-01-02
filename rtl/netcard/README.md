# netcard: cluster network card datapath

The cluster network card implements Kubernetes networking contracts, not a
vendor product: pod-to-pod forwarding decisions (CNI), Service load balancing
(kube-proxy) and NetworkPolicy, in one pipeline. Its tables are compiled by
firmware from the upstream objects Service, EndpointSlice, NetworkPolicy and
Pod labels. The reference behaviour is Cilium's eBPF datapath: Maglev backend
selection, security identities derived from labels, default deny for selected
pods, per-rule counters and a flow log in the spirit of Hubble.

Files: `netcard.sv` (top: input register, alignment, counters, flow log),
`netcard_lb.sv` (stage a), `netcard_policy.sv` (stages b and c).

## Pipeline

One parsed IPv4 header per cycle, no back-pressure on the header path, 6 cycles
from `hdr_valid` to `out_valid`:

| Cycle | Stage | Work |
|---|---|---|
| 0 | input | register the header and `now` |
| 1 | L1 | Service CAM match on (VIP, port, proto); CRC-32 of the 5-tuple; affinity index |
| 2 | L2 | Maglev lookup, ClientIP affinity check and refresh, endpoint read, DNAT |
| 3 | P1 | identity CAM lookup of source IP and of the destination after DNAT |
| 4 | P2 | NetworkPolicy rule match and verdict |
| 5 | out | result, per-rule / per-service / verdict counters, flow-log record |

### Service lookup and Maglev

A Service port becomes one service entry (VIP, port, protocol, affinity flag,
affinity timeout). Its ready endpoints from EndpointSlices become endpoint
entries (pod IP, target port, ready bit). Each service owns an `M`-slot lookup
table (default 64) whose slots hold endpoint indices. The hardware computes
`slot = CRC-32(src IP, dst IP, src port, dst port, proto) mod M` (the IEEE CRC,
the same as zlib, over the 13 header bytes in network order) and reads the
endpoint from the table, so one flow always lands on the same backend.

Firmware fills the table with the Maglev algorithm: each backend gets a
permutation `offset + j * skip (mod M)` from a hash of its address. Cilium uses a
prime `M`; here `M` is a power of two so the slot is the low CRC bits, and `skip`
is forced odd, which keeps it coprime with `M` and makes each permutation visit
every slot. When an endpoint goes away, firmware refills only that endpoint's
slots, round robin over the survivors in their permutation order, so flows of
the remaining endpoints do not move (see the measurements below).

### ClientIP session affinity

The affinity table (`A` entries, default 16) is indexed by the XOR-fold of the
client IP with the service index. An entry (service, client IP, endpoint, last
seen) overrides the Maglev choice while `now - last_seen <= timeout` and its
endpoint is still ready. Every packet of an affinity service refreshes the
entry, as kube-proxy does. The entry is read, checked and written in the same
cycle, so back-to-back packets of one client see each other's updates. `now` is
a seconds counter from the RTC. Programming table 5 flushes the table.

### Identities and NetworkPolicy

Firmware gives every pod IP a numeric security identity derived from its labels
(as Cilium does) and two flags: selected by an ingress policy, selected by an
egress policy. Addresses missing from the table get the reserved identity WORLD
(2). NetworkPolicy allow rules compile to (direction, subject identity, peer
identity or 0 for any, protocol or 0 for any, port range). Ports are matched
after DNAT, that is against the pod port, as NetworkPolicy specifies.

```
allowed = (destination not ingress-isolated or an ingress rule matches)
      and (source not egress-isolated or an egress rule matches)
verdict = 2 (drop, no ready backend) if the service has no ready endpoint
          1 (drop, policy)           if not allowed
          0 (forward)                otherwise
```

### Counters and flow log

Per rule: hits of the lowest matching ingress rule and of the lowest matching
egress rule when that direction is isolated. Per service: packets. Global:
forwarded, dropped by policy, dropped without backend, flow-log records lost.
The flow log is a valid/ready stream of 154-bit records
`{src IP, dst IP, proto, src port, dst port, verdict, backend IP, backend port}`
through an `FL`-deep FIFO (default 8); when the consumer stalls and the FIFO is
full, records are counted as lost, like a full perf ring in Cilium.

## Interface

| Port | Dir | Width | Meaning |
|---|---|---|---|
| `prog_valid` | in | 1 | table write, always accepted |
| `prog_tbl` | in | 3 | 0 SVC, 1 EP, 2 MAGLEV, 3 IDENT, 4 RULE, 5 AFFINITY flush |
| `prog_addr` | in | `PAW` (10) | SVC: service; EP: `svc*E + ep`; MAGLEV: `svc*M + slot`; IDENT, RULE: entry |
| `prog_data` | in | 80 | entry, layouts in the header comment of `netcard.sv` |
| `hdr_valid`, `hdr_src`, `hdr_dst`, `hdr_proto`, `hdr_sport`, `hdr_dport` | in | 1, 32, 32, 8, 16, 16 | parsed header |
| `now` | in | 16 | seconds |
| `out_valid`, `out_verdict` | out | 1, 2 | result and verdict |
| `out_dst`, `out_dport` | out | 32, 16 | destination after DNAT |
| `out_svc_hit`, `out_svc`, `out_ep`, `out_aff_hit` | out | 1, log2 S, log2 E, 1 | service, endpoint, affinity used |
| `out_src_id`, `out_dst_id` | out | 16, 16 | security identities |
| `fl_valid` / `fl_ready`, `fl_data` | out / in, out | 1, 154 | flow-log stream |
| `cnt_addr`, `cnt_data` | in, out | `CAW` (8), 32 | counters, `cnt_addr = {class, index}`: class 0 rule, 1 service, 2 globals (forwarded, policy drops, no-backend drops, lost records); with `CAW = 8` that is `0x00+r`, `0x40+s`, `0x80`..`0x83`; one-cycle latency |

Parameters: `S` services (4), `E` endpoints per service (4), `M` Maglev slots (64),
`A` affinity entries (16), `I` identities (16), `R` rules (16), `FL` flow-log depth (8),
`PAW` programming address width (10), `CAW` counter address width (8). The emulator's card
(`emu/netcard/Makefile`) uses S=128, E=8, M=64, A=64, I=512, R=1024, FL=64, PAW=13, CAW=12.

## Measured

Reference model and table compiler: `sim/netcard/netcard_ref.py` (the same
datapath in Python plus the firmware side: Maglev build and minimal-disruption
removal). The testbench sends headers back to back and checks every result,
every flow-log record and every counter against the model.

Scenario: ClusterIP `10.96.0.10:80` with three endpoints, 1000 flows sent twice,
endpoint `10.244.1.13` removed, the 1000 flows again; ClusterIP `10.96.0.20:443`
with ClientIP affinity and a 10 s timeout; a UDP service without endpoints;
twelve NetworkPolicy cases (ingress allow from the right identity, deny from
another identity, port ranges, egress-isolated pod allowed only DNS and the web
port, traffic from outside the cluster); a burst of 20 headers while the
flow-log consumer stalls.

| Item | Value | Log |
|---|---|---|
| Testbench | PASS: 3112 headers, 3112 results, 3100 flow records, all counters match | `logs/rtl-a2/netcard.sim.log` |
| Throughput, latency | 1 header per cycle, 6 cycles | `logs/rtl-a2/netcard.sim.log` |
| Distribution of 1000 flows | 344 / 328 / 328 | `logs/rtl-a2/netcard.lb-analysis.log` |
| Same flow, second pass | same backend for 1000 of 1000 | same |
| Endpoint removal | 328 of 328 flows of the removed endpoint moved, 0 of 672 others moved; then 518 / 482 | same |
| Session affinity | each client stays on one backend while fresh; after expiry (t = 130 s, last seen 105 s) the first connection is re-balanced and the rest follow it; same after a flush | same |
| Flow-log stall | 8 records kept, 12 counted as lost | `logs/rtl-a2/netcard.sim.log` (counter `0x83`) |
| Verilator `-Wall` lint | clean | `logs/rtl-a2/netcard.lint.log` |
| Gate-level run (Yosys netlist, Icarus) | PASS, trace.out identical to RTL (6236 lines) | `logs/rtl-a2/netcard.gatesim.log` |
| Yosys generic synthesis | 25427 cells, 7488 flip-flops | `logs/rtl-a2/netcard.yosys.log` |

Run: `sim/netcard/run.sh`; then `python3 sim/netcard/netcard_ref.py --analyze sim/netcard/trace.out`.
