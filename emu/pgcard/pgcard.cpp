// Harness: clocks the Verilated pgcard_top and exposes page DMA, scans and
// CRC-32C to the card firmware (Go, through cgo). The caller serializes access.
#include "pgcard.h"
#include "Vpgcard_top.h"
#include "verilated.h"
#include <cstring>
#include <memory>

struct pgc {
  std::unique_ptr<VerilatedContext> ctx;
  std::unique_ptr<Vpgcard_top> top;
  pgc_stats_t st{};
};

static void tick(pgc *c) {
  Vpgcard_top *t = c->top.get();
  t->clk = 1;
  t->eval();
  t->clk = 0;
  t->eval();
  c->st.cycles++;
}

pgc_t *pgc_new(void) {
  pgc *c = new pgc;
  c->ctx = std::make_unique<VerilatedContext>();
  c->top = std::make_unique<Vpgcard_top>(c->ctx.get());
  Vpgcard_top *t = c->top.get();
  t->rst = 1;
  for (int i = 0; i < 4; i++) tick(c);
  t->rst = 0;
  tick(c);
  c->st = pgc_stats_t{};
  return c;
}

void pgc_free(pgc_t *c) { delete c; }

uint64_t pgc_load_page(pgc_t *c, const uint8_t *page) {
  Vpgcard_top *t = c->top.get();
  uint64_t c0 = c->st.cycles;
  for (uint32_t a = 0; a < PGC_PAGE_WORDS; a++) {
    uint64_t w;
    memcpy(&w, page + 8 * a, 8);   // little-endian host, as the page layout
    t->dma_we = 1;
    t->dma_addr = a;
    t->dma_wdata = w;
    tick(c);
  }
  t->dma_we = 0;
  uint64_t n = c->st.cycles - c0;
  c->st.dma_cycles += n;
  c->st.pages_loaded++;
  return n;
}

void pgc_write_word(pgc_t *c, uint32_t addr, uint64_t w) {
  Vpgcard_top *t = c->top.get();
  t->dma_we = 1;
  t->dma_addr = addr & (PGC_PAGE_WORDS - 1);
  t->dma_wdata = w;
  tick(c);
  t->dma_we = 0;
  c->st.dma_cycles++;
}

int pgc_scan(pgc_t *c, const pgc_snap_t *s, const pgc_pred_t *p, uint16_t first, uint16_t last,
             pgc_out_t *out, int max, uint64_t *cycles, uint32_t *ntup) {
  Vpgcard_top *t = c->top.get();
  t->snap_xmin = s->xmin;
  t->snap_xmax = s->xmax;
  for (int i = 0; i < PGC_NXIP; i++) t->snap_xip[i] = s->xip[i];
  t->snap_xcnt = s->xcnt > 255 ? 255 : s->xcnt;
  t->snap_overflow = s->overflow ? 1 : 0;
  t->cur_xid = s->cur_xid;
  t->cur_cid = s->cur_cid;
  uint64_t toff = 0;
  uint32_t w8 = 0, op = 0;
  for (uint32_t k = 0; k < PGC_NTERM; k++) {
    uint64_t v = 0;
    if (k < p->n) {
      toff |= (uint64_t)(p->off[k] & 0x1FFF) << (13 * k);
      w8 |= (p->w8[k] ? 1u : 0u) << k;
      op |= (p->op[k] & 7u) << (3 * k);
      v = (uint64_t)p->val[k];
    }
    t->term_val[2 * k] = (uint32_t)v;
    t->term_val[2 * k + 1] = (uint32_t)(v >> 32);
  }
  t->nterm = p->n;
  t->term_off = toff;
  t->term_w8 = w8;
  t->term_op = op;
  t->first_off = first;
  t->last_off = last;
  t->out_ready = 1;
  t->start_valid = 1;
  t->eval();
  uint64_t c0 = c->st.cycles;
  int n = 0;
  bool started = false;
  for (uint64_t guard = 0; guard < 1000000; guard++) {
    bool fire_start = t->start_valid && t->start_ready;
    bool fire_out = t->out_valid && t->out_ready;
    if (fire_out) {
      if (n < max) {
        out[n].off = t->out_off;
        out[n].kind = t->out_kind;
        out[n].res = t->out_res;
        out[n].xid = t->out_xid;
      }
      n++;
    }
    bool is_done = t->done;
    if (is_done && started) {
      if (ntup) *ntup = t->done_ntup;
      break;
    }
    tick(c);
    if (fire_start) {
      started = true;
      t->start_valid = 0;
      t->eval();
    }
  }
  uint64_t cyc = c->st.cycles - c0;
  if (cycles) *cycles = cyc;
  c->st.scan_cycles += cyc;
  c->st.scans++;
  c->st.tuples += ntup ? *ntup : 0;
  c->st.outputs += n;
  return n < max ? n : max;
}

uint32_t pgc_crc32c(pgc_t *c, const uint8_t *data, uint32_t len, uint64_t *cycles) {
  if (len == 0) {   // CRC-32C of the empty message
    if (cycles) *cycles = 0;
    return 0;
  }
  Vpgcard_top *t = c->top.get();
  uint64_t c0 = c->st.cycles;
  uint32_t pos = 0;
  bool first = true;
  do {
    uint32_t n = len - pos > 8 ? 8 : len - pos;
    uint64_t w = 0;
    memcpy(&w, data + pos, n);
    pos += n;
    t->crc_valid = n > 0 ? 1 : 0;
    t->crc_first = first;
    t->crc_last = pos == len;
    t->crc_data = w;
    t->crc_nbytes = n;
    first = false;
    tick(c);
  } while (pos < len);
  t->crc_valid = 0;
  t->eval();
  while (!t->crc_out_valid) tick(c);   // result is registered one clock after the last beat
  uint32_t r = t->crc_out;
  uint64_t cyc = c->st.cycles - c0;
  if (cycles) *cycles = cyc;
  c->st.crc_cycles += cyc;
  c->st.crc_bytes += len;
  c->st.crc_msgs++;
  return r;
}

void pgc_stats(pgc_t *c, pgc_stats_t *out) { *out = c->st; }
