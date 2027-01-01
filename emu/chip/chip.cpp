// Harness: clocks the Verilated ose_top, services its memory port with an SRAM/DRAM latency
// model and exposes a transaction interface to the firmware (Go, through cgo).
#include "chip.h"
#include "Vose_top.h"
#include "verilated.h"
#include "verilated_vcd_c.h"
#include <sys/mman.h>
#include <cstring>
#include <vector>
#include <memory>

namespace {
constexpr int KEYW = 64;
constexpr int NSUB = 256;
}

struct chip {
  std::unique_ptr<VerilatedContext> ctx;
  std::unique_ptr<Vose_top> top;
  VerilatedVcdC *vcd = nullptr;
  uint64_t *mem = nullptr;
  size_t mem_words = 0;
  // region bases (words)
  uint32_t b_ht, b_dir, b_keys, b_slot, b_ring, b_subs, b_cmdk, b_sfree, b_dfree;
  uint32_t n_ht, n_dir, n_slot, n_ring;
  uint32_t lat_sram, lat_dram;
  // memory model state
  bool pending = false, ack_given = false;
  uint32_t cnt = 0;
  std::vector<chip_resp_t> resps;
  std::vector<chip_event_t> events;
  chip_stats_t st{};
  uint64_t last_cmd_cycles = 0;
};

static bool is_dram(chip *c, uint32_t a) {
  // keys, version slots and the revision ring live in DRAM; the index and buffers in SRAM
  return (a >= c->b_keys && a < c->b_keys + (uint64_t)c->n_dir * KEYW) ||
         (a >= c->b_slot && a < c->b_ring + c->n_ring);
}

static void edge(chip *c) {
  Vose_top *t = c->top.get();
  // capture handshakes that complete at this edge
  if (t->resp_valid && t->resp_ready) {
    chip_resp_t r;
    r.status = t->resp_status; r.last = t->resp_last; r.rev = t->resp_rev;
    r.slot = t->resp_slot; r.dir = t->resp_dir; r.rec_rev = t->rec_rev; r.rec_crev = t->rec_crev;
    r.rec_prev = t->rec_prev; r.rec_lease = t->rec_lease; r.rec_vptr = t->rec_vptr;
    r.rec_vlen = t->rec_vlen; r.rec_flags = t->rec_flags; r.count = t->resp_count;
    c->resps.push_back(r);
  }
  if (t->ev_valid && t->ev_ready) {
    chip_event_t e;
    e.rev = t->ev_rev; e.slot = t->ev_slot; e.cycle = c->st.cycles;
    for (int i = 0; i < 4; i++)
      e.match[i] = (uint64_t)t->ev_match[2 * i] | ((uint64_t)t->ev_match[2 * i + 1] << 32);
    c->events.push_back(e);
  }
  t->clk = 1;
  t->eval();
  c->ctx->timeInc(1);
  if (c->vcd) c->vcd->dump(c->ctx->time());
  t->clk = 0;
  t->eval();
  c->ctx->timeInc(1);
  if (c->vcd) c->vcd->dump(c->ctx->time());
  c->st.cycles++;
  // memory model: react to the outputs after the edge
  if (c->ack_given) {
    t->mem_ack = 0;
    c->ack_given = false;
  } else if (t->mem_req && !c->pending) {
    c->pending = true;
    c->cnt = is_dram(c, t->mem_addr) ? c->lat_dram : c->lat_sram;
  }
  if (c->pending && --c->cnt == 0) {
    uint32_t a = t->mem_addr;
    bool d = is_dram(c, a);
    if (a >= c->mem_words) a = 0;  // out of range: harmless read of word 0
    if (t->mem_we) { c->mem[a] = t->mem_wdata; d ? c->st.dram_writes++ : c->st.sram_writes++; }
    else { t->mem_rdata = c->mem[a]; d ? c->st.dram_reads++ : c->st.sram_reads++; }
    t->mem_ack = 1;
    c->ack_given = true;
    c->pending = false;
  }
  t->eval();
}

extern "C" {

chip_t *chip_new(const chip_cfg_t *cfg) {
  chip *c = new chip();
  c->ctx.reset(new VerilatedContext);
  c->ctx->traceEverOn(true);
  c->top.reset(new Vose_top(c->ctx.get()));
  c->n_ht = 1u << cfg->log2_buckets;
  c->n_dir = 1u << cfg->log2_dirs;
  c->n_slot = 1u << cfg->log2_slots;
  c->n_ring = 1u << cfg->log2_ring;
  c->lat_sram = cfg->lat_sram ? cfg->lat_sram : 1;
  c->lat_dram = cfg->lat_dram ? cfg->lat_dram : 1;
  uint32_t a = 0;
  c->b_cmdk = a;  a += KEYW;
  c->b_subs = a;  a += NSUB * (KEYW + 1);
  c->b_ht = a;    a += c->n_ht;
  c->b_dir = a;   a += 2 * c->n_dir;
  c->b_dfree = a; a += c->n_dir;
  c->b_sfree = a; a += c->n_slot;
  c->b_keys = a;  a += c->n_dir * KEYW;
  c->b_slot = a;  a += 8 * c->n_slot;
  c->b_ring = a;  a += c->n_ring;
  c->mem_words = a;
  // lazily zeroed pages: untouched memory costs nothing
  c->mem = (uint64_t *)mmap(nullptr, a * 8ull, PROT_READ | PROT_WRITE,
                            MAP_PRIVATE | MAP_ANONYMOUS | MAP_NORESERVE, -1, 0);
  Vose_top *t = c->top.get();
  t->base_ht = c->b_ht; t->ht_mask = c->n_ht - 1;
  t->base_dir = c->b_dir; t->base_keys = c->b_keys; t->max_dir = c->n_dir;
  t->base_slot = c->b_slot; t->max_slot = c->n_slot;
  t->base_ring = c->b_ring; t->ring_mask = c->n_ring - 1;
  t->base_subs = c->b_subs; t->base_cmdk = c->b_cmdk;
  t->base_sfree = c->b_sfree; t->base_dfree = c->b_dfree;
  t->resp_ready = 1; t->ev_ready = 1;
  chip_reset(c);
  return c;
}

void chip_reset(chip_t *c) {
  Vose_top *t = c->top.get();
  t->rst = 1; t->cmd_valid = 0; t->mem_ack = 0;
  for (int i = 0; i < 4; i++) edge(c);
  t->rst = 0;
  edge(c);
}

void chip_free(chip_t *c) {
  chip_trace_close(c);
  c->top->final();
  munmap(c->mem, c->mem_words * 8ull);
  delete c;
}

void chip_write_key(chip_t *c, const uint8_t *key, uint32_t len) {
  uint32_t words = (len + 7) / 8;
  for (uint32_t i = 0; i < words; i++) {
    uint64_t w = 0;
    for (uint32_t b = 0; b < 8 && i * 8 + b < len; b++) w |= (uint64_t)key[i * 8 + b] << (8 * b);
    c->mem[c->b_cmdk + i] = w;
  }
  for (uint32_t i = words; i < KEYW; i++) c->mem[c->b_cmdk + i] = 0;
  c->st.dma_words += words;
}

uint32_t chip_key_len(chip_t *c, uint32_t dir) {
  return (uint32_t)((c->mem[c->b_dir + 2 * dir] >> 16) & 0xffff);
}

void chip_read_key(chip_t *c, uint32_t dir, uint8_t *out, uint32_t len) {
  const uint64_t *k = &c->mem[c->b_keys + (uint64_t)dir * KEYW];
  for (uint32_t i = 0; i < len; i++) out[i] = (uint8_t)(k[i / 8] >> (8 * (i % 8)));
  c->st.dma_words += (len + 7) / 8;
}

void chip_read_slot(chip_t *c, uint32_t slot, chip_slot_t *o) {
  const uint64_t *s = &c->mem[c->b_slot + (uint64_t)slot * 8];
  o->rev = s[0]; o->crev = s[1]; o->prev = (uint32_t)(s[2] >> 32); o->dir = (uint32_t)s[2];
  o->lease = s[3]; o->vptr = s[4]; o->vlen = (uint32_t)(s[5] >> 32); o->flags = (uint32_t)s[5];
  c->st.dma_words += 6;
}

int chip_cmd(chip_t *c, uint8_t op, uint16_t len, uint64_t rev, uint64_t vptr, uint32_t vlen,
             uint64_t lease, uint32_t arg, uint64_t rev2) {
  Vose_top *t = c->top.get();
  c->resps.clear();
  uint64_t start = c->st.cycles;
  t->cmd_op = op; t->cmd_len = len; t->cmd_rev = rev; t->cmd_vptr = vptr; t->cmd_vlen = vlen;
  t->cmd_lease = lease; t->cmd_arg = arg; t->cmd_rev2 = rev2;
  t->cmd_valid = 1;
  t->eval();
  uint64_t guard = 0;
  for (;;) {
    bool fire = t->cmd_valid && t->cmd_ready;
    edge(c);
    if (fire) t->cmd_valid = 0;
    if (!c->resps.empty() && c->resps.back().last) break;
    if (++guard > 4000000000ull) return -1;
  }
  c->st.commands++;
  c->last_cmd_cycles = c->st.cycles - start;
  return 0;
}

const chip_resp_t *chip_resps(chip_t *c, uint32_t *n) { *n = c->resps.size(); return c->resps.data(); }
const chip_event_t *chip_events(chip_t *c, uint32_t *n) { *n = c->events.size(); return c->events.data(); }
void chip_clear_events(chip_t *c) { c->events.clear(); }
uint64_t chip_cmd_cycles(chip_t *c) { return c->last_cmd_cycles; }

void chip_stats(chip_t *c, chip_stats_t *o) {
  *o = c->st;
  o->cur_rev = c->top->cur_rev;
  o->compact_rev = c->top->compact_rev;
  o->slots_used = c->top->slots_used;
  o->keys_used = c->top->keys_used;
}

int chip_trace_open(chip_t *c, const char *path) {
  if (c->vcd) return 0;
  c->vcd = new VerilatedVcdC;
  c->top->trace(c->vcd, 2);
  c->vcd->open(path);
  return 0;
}

void chip_trace_close(chip_t *c) {
  if (!c->vcd) return;
  c->vcd->close();
  delete c->vcd;
  c->vcd = nullptr;
}

}  // extern "C"
