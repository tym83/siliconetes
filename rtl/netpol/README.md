# netpol_card

Policy datapath of the "Cilium card": identity-based ingress verdicts at line rate, one packet header per
clock. The card's parser extracts the security identities of source and destination (as Cilium does from
its ipcache), the destination port and the protocol; this block decides ALLOW or DENY and counts hits.

Rule semantics follow Cilium: a rule allows traffic to endpoints with identity `dst` from identity `src`
(or from any identity with `src_any=1`) on port `dport` (0 = any) and protocol `proto` (0 = any). An endpoint
selected by at least one enabled rule is in default deny: only traffic matching one of its rules passes.
An endpoint selected by no rule is in default allow.

## Interface

| Port | Dir | Width | Meaning |
|---|---|---|---|
| `clk`, `rst` | in | 1 | clock, synchronous active-high reset (clears rule enables and counters) |
| `pkt_valid` | in | 1 | header present this clock (no back-pressure) |
| `pkt_src`, `pkt_dst` | in | 16 | source and destination security identity |
| `pkt_dport` | in | 16 | destination port |
| `pkt_proto` | in | 8 | IP protocol (6 TCP, 17 UDP, ...) |
| `v_valid` | out | 1 | verdict present, 3 clocks after the header |
| `v_allow` | out | 1 | 1 ALLOW, 0 DENY |
| `v_selected` | out | 1 | the destination is selected by some rule (default deny applies) |
| `v_hit`, `v_rule` | out | 1, log2(R) | allowed by rule `v_rule` (lowest matching index) |
| `prog_valid`, `prog_idx` | in | 1, log2(R) | write one rule |
| `prog_en`, `prog_dst`, `prog_src`, `prog_src_any`, `prog_dport`, `prog_proto` | in | 1, 16, 16, 1, 16, 8 | rule fields |
| `cnt_clear` | in | 1 | zero all counters |
| `cnt_idx` | in | log2(R+2) | counter to read: 0..R-1 rule hits, R default-deny drops, R+1 default-allow passes |
| `cnt_data` | out | `CW` | counter value, one clock after `cnt_idx` |

Parameters: `R` rules (16), `CW` counter width (32).

## Pipeline

Stage 1 registers the header. Stage 2 compares it with all `R` rules in parallel and registers two
`R`-bit vectors (selected, matched). Stage 3 priority-encodes the lowest matching rule, registers the
verdict and increments exactly one counter, so there are no read-modify-write hazards at one packet per
clock. A rule write takes effect for headers that reach stage 2 on the next clock.

## Measured

`sim/netpol/tb_netpol_card.sv` programs a three-tier policy set (frontend, backend, db, monitoring, DNS,
world), sends 400 headers back to back, checks every verdict and all 18 counters, then clears the
counters, deletes three rules (the frontend falls back to default allow) and adds one, and sends another
400 headers. Expected verdicts and counters come from the Python reference model in
`sim/netpol/gen_vectors.py` (554 allowed, 246 denied).

- 800 of 800 verdicts and 36 of 36 counter reads match; each burst of 400 headers is accepted in 400 clocks
  and the verdict latency is 3 clocks (`logs/rtl-a/netpol.sim.log`).
- Verilator `-Wall` lint clean (`logs/rtl-a/netpol.lint.log`).
- Yosys 0.33 generic synthesis: 5784 cells, 1634 flip-flops (`logs/rtl-a/netpol.yosys.log`).

Run: `sim/netpol/run.sh`.
