# boot_ctrl

Power-on and boot sequencer of the Kubernetes computer. It brings the machine from power-good to serving
the Kubernetes API in a fixed order: release resets, test the object memory, measure the firmware and the
signed desired state against a fused reference, let the object store replay its persisted log, and only
then release the CPU complex. Every step reports on the console, and any failure stops the machine before
the CPU runs a single instruction.

## Steps

| `boot_step` | Step | What happens |
|---|---|---|
| 0 | POWER | wait until `pwr_good` (synchronized) has been stable for `PG_STABLE` cycles |
| 1 | IO | release `rst_io` first, so the console UART can report every later step |
| 2 | MEM | release `rst_mem`; print `KS BOOT` |
| 3 | BIST | March C- over the SRAM port; a fault halts with E1 and the failing word in `bist_fail_addr` |
| 4 | MEASURE | read the NVM image header, stream firmware and bundle into SHA-256, compare the digest with `otp_ref` |
| 5 | REPLAY | release `rst_ose`, request the object log replay from the object store |
| 6 | CPU | release `rst_cpu` |
| 7 | SERVING | `serving = 1` |
| 15 | HALTED | `halted = 1`, `boot_err` holds the reason, the CPU stays in reset |

Resets are released `RST_GAP` cycles apart. If `pwr_good` drops at any time after it was seen, the
sequencer asserts all resets again and returns to POWER; when power returns, the machine boots from the
beginning.

March C- (word-oriented, solid backgrounds of all zeros and all ones): up(w0); up(r0,w1); up(r1,w0);
down(r0,w1); down(r1,w0); up(r0). It detects stuck-at and transition faults and coupling faults between words
(with solid backgrounds, coupling between bits of one word is not covered; the testbench injects stuck-at
faults); a read-then-write element takes two cycles per word, so the test takes `11 * 2**SRAM_AW` cycles. During BIST,
`bist_active` tells the chip top to give the SRAM port to the boot controller instead of the object store.

## NVM image and measurement

The NVM holds 32-bit words with bytes in big-endian order: word 0 is the magic `KSB1` (0x4B534231), word 1
is `{firmware words[15:0], bundle words[15:0]}`, then the firmware, then the desired-state bundle, then the
persisted object log. The measured message is firmware followed by bundle. The controller pads it itself
(a 0x80000000 word, zeros, the 64-bit length in bits) into 512-bit blocks and feeds them to
`rtl/sha256/sha256_core.sv` (66 cycles per block); while the core compresses one block, the next block is
already being fetched. The digest stays on `meas_digest` for attestation. On a match, the word address of
the object log goes to the object store as `ose_replay_base`.

## Interface

| Port | Dir | Width | Meaning |
|---|---|---|---|
| `clk`, `rst` | in | 1 | clock, power-on reset from the always-on domain |
| `pwr_good` | in | 1 | power-good, asynchronous |
| `rst_io`, `rst_mem`, `rst_ose`, `rst_cpu` | out | 1 | domain resets, active high |
| `bist_active`, `sram_en`, `sram_we`, `sram_addr`, `sram_wdata`, `sram_rdata` | | | SRAM port (1-cycle read latency) |
| `bist_fail_addr` | out | `SRAM_AW` | first failing word |
| `nvm_present` | in | 1 | storage detected |
| `nvm_req_valid/nvm_req_ready`, `nvm_req_addr`, `nvm_rsp_valid`, `nvm_rsp_data` | | | NVM word read port, one request outstanding, any latency |
| `otp_ref` | in | 256 | fused reference digest of firmware and bundle |
| `otp_blank_ok` | in | 1 | fuse: allow the blank-machine boot without storage |
| `ose_replay_req`, `ose_replay_blank`, `ose_replay_base` | out | | replay request to the object store (held until done or error) |
| `ose_replay_done`, `ose_replay_err` | in | 1 | replay result |
| `boot_step`, `boot_err`, `serving`, `halted` | out | | boot status register |
| `meas_digest` | out | 256 | measured digest |
| `con_valid/con_ready`, `con_data` | out/in/out | | console byte stream to the UART transmit FIFO |

Parameters: `PG_STABLE` (8), `RST_GAP` (4), `SRAM_AW` (6), `SRAM_DW` (8), `NVM_AW` (16), `TO_NVM`
(64 cycles), `TO_REPLAY` (1024 cycles).

## Error codes and console

| `boot_err` | Console | Cause |
|---|---|---|
| 1 | `BIST FAIL` | object memory SRAM fault |
| 2 | `NVM NONE` | no storage and the blank boot is fused off |
| 3 | `IMAGE BAD` | wrong image magic |
| 4 | `NVM TIMEOUT` | storage stopped answering |
| 5 | `HASH BAD` | firmware or bundle differ from the fused digest |
| 6 | `REPLAY FAIL` | the object store reported a replay error |
| 7 | `REPLAY FAIL` | the replay did not finish within `TO_REPLAY` |

Every halt ends with the line `HALT E<code>`. A good boot prints `KS BOOT`, `BIST OK`, `HASH OK` (or
`NVM NONE BLANK`), `REPLAY OK` and `SERVING`, each ending with CR LF.

## Without a clock, without storage, with failed object memory

Without a clock nothing in the machine moves: every block, including this one, is synchronous, so no step
starts, the console stays silent and the CPU complex never runs. The reset outputs of `boot_ctrl` are
flip-flops and hold no defined value until the first clock edge, so the chip top combines the power-on
reset into every domain reset (`por | rst_x`); this keeps all blocks in reset for as long as there is no
clock, and the sequence starts at the first edges after the clock appears.

Without storage (`nvm_present = 0`), the machine has no firmware image or desired state to measure. If the
`otp_blank_ok` fuse allows it, it boots as a blank machine: the object store starts empty
(`ose_replay_blank = 1`), the CPU complex is released, and the machine serves an empty API that an operator
or a GitOps card can fill. If the fuse forbids it, the machine halts with E2, which is the setting for a
deployment that must never run without its signed desired state.

With failed object memory, the machine does not start. A stuck or coupled cell in the object-memory SRAM is
found by March C- before any object is written; the boot halts with E1 and reports the failing word. If the
memory passes but the object store cannot rebuild its state from the persisted log, the replay reports an
error and the boot halts with E6; a replay that hangs halts with E7. In every case the CPU complex stays in
reset, so no controller acts on a partial or corrupted object store.

## Measured

From `sim/boot/run.sh` (`logs/rtl-b/boot.sim.log`), with a 64 x 8 SRAM, an NVM model with a 3-cycle read
latency, a console that accepts a byte per cycle, and an image of 20 firmware words and a 16-word bundle
(36 words, three SHA-256 blocks) whose reference digest `gen_vectors.py` computes with Python `hashlib`.
The hardware digest matches it: `d4d0c331...5f09615c`. Cycles are counted from `pwr_good` rising.

| Step reached | Cycle |
|---|---|
| IO (power-good synchronized and stable) | 10 |
| MEM | 14 |
| BIST | 28 |
| MEASURE (BIST took 704 cycles) | 732 |
| REPLAY (header, 36 words, 3 blocks, compare, `HASH OK`) | 1015 |
| CPU | 1051 |
| SERVING | 1067 |

| Scenario | Outcome | Cycle |
|---|---|---|
| brownout while serving, then power back | POWER with all resets asserted, re-boot to SERVING | 1067 after power returns |
| stuck-at-1, bit 3 of word 0x2A | HALT E1, `bist_fail_addr` 0x2A | 200 |
| stuck-at-0, bit 7 of word 0x05 | HALT E1, `bist_fail_addr` 0x05 | 254 |
| one flipped firmware bit | HALT E5 | 1036 |
| bad magic | HALT E3 | 769 |
| no NVM, blank boot allowed | SERVING with an empty object store | 802 |
| no NVM, blank boot fused off | HALT E2 | 764 |
| NVM does not answer | HALT E4 | 831 |
| replay error (failed object memory) | HALT E6 | 1075 |
| replay never finishes | HALT E7 | 2078 |

- Verilator `-Wall` lint clean with the real `sha256_core` (`logs/rtl-b/boot.lint.log`).
- Yosys 0.33 generic synthesis of `boot_ctrl` with `sha256_core`: 11060 cells, 1742 flip-flops, of which the
  SHA-256 core is 6981 cells and 1066 flip-flops (`logs/rtl-b/boot.yosys.log`).
- The gate-level run gives a `trace.out` identical to the RTL run (`logs/rtl-b/boot.gl.log`).

Run: `sim/boot/run.sh`; regenerate the vectors with `python3 sim/boot/gen_vectors.py`.
