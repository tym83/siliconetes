// C interface of the emulated object-store chip (Verilated RTL + memory and DMA model).
#ifndef SILICONETES_CHIP_H
#define SILICONETES_CHIP_H
#include <stdint.h>
#ifdef __cplusplus
extern "C" {
#endif

typedef struct chip chip_t;

typedef struct {
  uint32_t log2_buckets, log2_dirs, log2_slots, log2_ring;
  uint32_t lat_sram, lat_dram;   // memory latency in cycles
} chip_cfg_t;

typedef struct {
  uint8_t  status, last;
  uint64_t rev;        // global revision after the command
  uint32_t slot, dir;
  uint64_t rec_rev, rec_crev;
  uint32_t rec_prev;
  uint64_t rec_lease, rec_vptr;
  uint32_t rec_vlen, rec_flags, count;
} chip_resp_t;

typedef struct {
  uint64_t rev;
  uint32_t slot;
  uint64_t match[4];   // 256 watch lanes
  uint64_t cycle;
} chip_event_t;

typedef struct {
  uint64_t rev, crev, lease, vptr;
  uint32_t prev, dir, vlen, flags;
} chip_slot_t;

typedef struct {
  uint64_t cycles, sram_reads, sram_writes, dram_reads, dram_writes, dma_words, commands;
  uint64_t cur_rev, compact_rev;
  uint32_t slots_used, keys_used;
} chip_stats_t;

chip_t *chip_new(const chip_cfg_t *cfg);
void chip_free(chip_t *c);
void chip_reset(chip_t *c);
// DMA into the command key buffer (zero padded), and reads of chip memory
void chip_write_key(chip_t *c, const uint8_t *key, uint32_t len);
uint32_t chip_key_len(chip_t *c, uint32_t dir);
void chip_read_key(chip_t *c, uint32_t dir, uint8_t *out, uint32_t len);
void chip_read_slot(chip_t *c, uint32_t slot, chip_slot_t *out);
// run one command until its last response; responses and events are buffered
int chip_cmd(chip_t *c, uint8_t op, uint16_t len, uint64_t rev, uint64_t vptr, uint32_t vlen,
             uint64_t lease, uint32_t arg, uint64_t rev2);
const chip_resp_t *chip_resps(chip_t *c, uint32_t *n);
const chip_event_t *chip_events(chip_t *c, uint32_t *n);
void chip_clear_events(chip_t *c);
void chip_stats(chip_t *c, chip_stats_t *out);
// optional signal trace (VCD) of the next commands
int chip_trace_open(chip_t *c, const char *path);
void chip_trace_close(chip_t *c);
uint64_t chip_cmd_cycles(chip_t *c);  // cycles of the last command

#ifdef __cplusplus
}
#endif
#endif
