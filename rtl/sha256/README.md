# sha256_core

SHA-256 compression core (FIPS 180-4) for the root of trust. The boot chain measures the firmware images and
the signed desired-state bundle with it before the CPU complex is released. Padding is done by the caller;
the core compresses padded 512-bit blocks, one round per clock. The interface is the same as `sha1_core`
and is kept stable because the boot controller instantiates this core.

## Interface

| Port | Dir | Width | Meaning |
|---|---|---|---|
| `clk`, `rst` | in | 1 | clock, synchronous active-high reset |
| `in_valid` / `in_ready` | in / out | 1 | block handshake; `in_ready` is high while the core is idle |
| `in_first` | in | 1 | 1: start a new message from the FIPS initial value; 0: chain from the current digest |
| `in_block` | in | 512 | padded block, big-endian, word W0 in `in_block[511:480]` |
| `digest` | out | 256 | H0..H7, H0 in `digest[255:224]` |
| `digest_valid` | out | 1 | high from the end of a block until the next block is accepted |

## State machine

`S_IDLE` (ready; load the schedule window and a..h from the IV or the previous digest) -> `S_ROUND`
(64 clocks; `W[t+16] = s1(W[t+14]) + W[t+9] + s0(W[t+1]) + W[t]`, round constant from a 64-entry case ROM)
-> `S_FINAL` (add a..h into H, raise `digest_valid`) -> `S_IDLE`.

## Measured

- Latency 66 clocks per block from the accepting edge to `digest_valid` (`logs/rtl-a/sha256.sim.log`).
- Test vectors (`sim/sha256/vectors.txt`, 22 blocks from `sim/sha256/gen_vectors.py`, final digests
  cross-checked with Python `hashlib`, `logs/rtl-a/sha256.vectors.log`): NIST "abc", empty string, the
  448-bit and 896-bit NIST messages, and 1000 `a` (16 blocks). Every intermediate digest is checked.
- Verilator `-Wall` lint clean (`logs/rtl-a/sha256.lint.log`).
- Yosys 0.33 generic synthesis: 6981 cells, 1066 flip-flops (`logs/rtl-a/sha256.yosys.log`).

Run: `sim/sha256/run.sh`.
