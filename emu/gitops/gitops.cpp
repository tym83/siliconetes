// Harness of the GitOps card: three Verilated blocks, each on its own clock, driven cycle by cycle.
#include "gitops.h"
#include "Vsha1_core.h"
#include "Vyaml_lexer.h"
#include "Vreconciler.h"
#include "verilated.h"
#include <cstring>
#include <vector>

#ifndef RECON_N
#define RECON_N 64
#endif

struct gcard {
  VerilatedContext ctx;
  Vsha1_core *sha;
  Vyaml_lexer *yl;
  Vreconciler *rc;
};

template <class T> static void edge(T *t) { t->clk = 1; t->eval(); t->clk = 0; t->eval(); }
template <class T> static void reset(T *t) {
  t->rst = 1; t->clk = 0; t->eval();
  for (int i = 0; i < 4; i++) edge(t);
  t->rst = 0; t->eval();
}

gcard_t *gcard_new(void) {
  gcard *g = new gcard();
  g->sha = new Vsha1_core(&g->ctx);
  g->yl = new Vyaml_lexer(&g->ctx);
  g->rc = new Vreconciler(&g->ctx);
  g->sha->in_valid = 0; reset(g->sha);
  g->yl->in_valid = 0; g->yl->out_ready = 1; reset(g->yl);
  g->rc->wr_en = 0; g->rc->kick = 0; g->rc->act_ready = 1; reset(g->rc);
  return g;
}

void gcard_free(gcard_t *g) {
  g->sha->final(); g->yl->final(); g->rc->final();
  delete g->sha; delete g->yl; delete g->rc; delete g;
}

uint64_t gcard_sha1(gcard_t *g, const uint8_t *msg, uint64_t len, uint8_t out[20]) {
  std::vector<uint8_t> m(msg, msg + len);
  m.push_back(0x80);
  while (m.size() % 64 != 56) m.push_back(0);
  uint64_t bits = len * 8;
  for (int i = 7; i >= 0; i--) m.push_back((uint8_t)(bits >> (8 * i)));
  Vsha1_core *t = g->sha;
  uint64_t cyc = 0;
  for (size_t b = 0; b < m.size() / 64; b++) {
    for (int w = 0; w < 16; w++) {
      const uint8_t *p = &m[b * 64 + w * 4];
      t->in_block[15 - w] = (uint32_t)p[0] << 24 | (uint32_t)p[1] << 16 | (uint32_t)p[2] << 8 | p[3];
    }
    t->in_first = b == 0;
    t->in_valid = 1;
    t->eval();
    while (!t->in_ready) { edge(t); cyc++; }
    edge(t); cyc++;  // the block is accepted on this edge
    t->in_valid = 0;
    t->eval();
    while (!t->digest_valid) { edge(t); cyc++; }
  }
  for (int i = 0; i < 5; i++) {
    uint32_t h = t->digest[4 - i];
    for (int k = 0; k < 4; k++) out[i * 4 + k] = (uint8_t)(h >> (24 - 8 * k));
  }
  return cyc;
}

uint32_t gcard_lex(gcard_t *g, const uint8_t *buf, uint32_t len, gtok_t *out, uint32_t cap, uint64_t *cycles) {
  Vyaml_lexer *t = g->yl;
  reset(t);
  uint32_t i = 0, n = 0;
  uint64_t cyc = 0;
  bool eof = false;
  while (!eof && cyc < 64ull * (len + 64)) {
    if (i < len) {
      t->in_valid = 1; t->in_data = buf[i]; t->in_last = (i == len - 1);
    } else {
      t->in_valid = 0; t->in_last = 0;
    }
    t->out_ready = 1;
    t->eval();
    bool take = t->in_valid && t->in_ready;
    if (t->out_valid) {
      if (n < cap) out[n] = {(uint8_t)t->out_type, (uint8_t)t->out_style, (uint32_t)t->out_off, (uint32_t)t->out_len};
      n++;
      if (t->out_type == 0xF) eof = true;
    }
    edge(t); cyc++;
    if (take) i++;
  }
  t->in_valid = 0; t->eval();
  *cycles = cyc;
  return n < cap ? n : cap;
}

void gcard_recon_write(gcard_t *g, int tbl, uint32_t idx, int vld, uint32_t key, uint32_t spec, uint32_t rep) {
  Vreconciler *t = g->rc;
  t->wr_tbl = tbl; t->wr_idx = idx; t->wr_vld = vld; t->wr_key = key; t->wr_spec = spec; t->wr_rep = rep;
  t->wr_en = 1;
  t->eval();
  while (!t->wr_ready) edge(t);
  edge(t);
  t->wr_en = 0;
  t->eval();
}

uint32_t gcard_recon_pass(gcard_t *g, gact_t *out, uint32_t cap, uint64_t *cycles) {
  Vreconciler *t = g->rc;
  uint32_t n = 0;
  uint64_t cyc = 0;
  t->act_ready = 1;
  t->kick = 1; t->eval(); edge(t); cyc++;
  t->kick = 0; t->eval();
  for (;;) {
    t->eval();
    bool dn = t->done;
    if (t->act_valid) {
      if (n < cap) out[n] = {(uint8_t)t->act_op, t->act_key, t->act_spec, t->act_arg};
      n++;
    }
    if (dn) break;
    edge(t); cyc++;
    if (cyc > 1000000) break;
  }
  edge(t);
  *cycles = cyc;
  return n < cap ? n : cap;
}

uint32_t gcard_recon_entries(void) { return RECON_N; }
