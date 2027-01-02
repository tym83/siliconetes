// Harness: clocks the Verilated kvcard_top and exposes the probe engine, the
// hash slot calculator and the key heap read port to the card model (Go,
// through cgo). The caller serializes access.
#include "kvcard.h"
#include "Vkvcard_top.h"
#include "verilated.h"
#include <cstring>
#include <memory>

struct kvc {
  std::unique_ptr<VerilatedContext> ctx;
  std::unique_ptr<Vkvcard_top> top;
  kvc_stats_t st{};
};

static void tick(kvc *c) {
  Vkvcard_top *t = c->top.get();
  t->clk = 1;
  t->eval();
  t->clk = 0;
  t->eval();
  c->st.cycles++;
}

kvc_t *kvc_new(uint32_t seed) {
  kvc *c = new kvc;
  c->ctx = std::make_unique<VerilatedContext>();
  c->top = std::make_unique<Vkvcard_top>(c->ctx.get());
  Vkvcard_top *t = c->top.get();
  t->seed = seed;
  t->rst = 1;
  for (int i = 0; i < 4; i++) tick(c);
  t->rst = 0;
  tick(c);
  // power-on: clear the slot table (the SRAM content is undefined after power-up)
  kvc_cmd_t f{};
  f.op = KVC_FLUSH;
  kvc_res_t r;
  uint64_t cyc;
  kvc_exec(c, &f, nullptr, 0, &r, 1, &cyc);
  c->st = kvc_stats_t{};
  return c;
}

void kvc_free(kvc_t *c) { delete c; }

int kvc_exec(kvc_t *c, const kvc_cmd_t *cmd, const uint8_t *key, uint32_t klen, kvc_res_t *out, int max,
             uint64_t *cycles) {
  Vkvcard_top *t = c->top.get();
  uint64_t c0 = c->st.cycles;
  t->cmd_op = cmd->op & 7;
  t->cmd_flags = cmd->flags & 7;
  t->cmd_val = cmd->val;
  t->cmd_isint = cmd->isint ? 1 : 0;
  t->cmd_exp = cmd->exp & 0xFFFFFFFFFFFFull;
  t->cmd_now = cmd->now & 0xFFFFFFFFFFFFull;
  t->cmd_kptr = cmd->kptr & ((1u << KVC_KEY_AW) - 1);
  t->cmd_cursor = cmd->cursor & ((1u << KVC_SLOT_AW) - 1);
  t->cmd_count = cmd->count > (1u << KVC_SLOT_AW) ? (1u << KVC_SLOT_AW) : cmd->count;
  t->res_ready = 1;
  t->cmd_valid = 1;
  for (;;) {
    t->eval();
    bool fire = t->cmd_ready;
    tick(c);
    if (fire) break;
  }
  t->cmd_valid = 0;
  bool keyop = cmd->op <= KVC_EXPIRE;
  if (keyop) {
    uint32_t nb = klen == 0 ? 1 : (klen + 7) / 8;
    for (uint32_t b = 0; b < nb; b++) {
      uint32_t n = klen - 8 * b > 8 ? 8 : klen - 8 * b;
      uint64_t w = 0;
      if (n) memcpy(&w, key + 8 * b, n);
      t->key_valid = 1;
      t->key_data = w;
      t->key_nbytes = n;
      t->key_last = b + 1 == nb;
      for (;;) {
        t->eval();
        bool fire = t->key_ready;
        tick(c);
        if (fire) break;
      }
    }
    t->key_valid = 0;
    t->key_last = 0;
    c->st.key_bytes += klen;
  }
  int n = 0;
  for (uint64_t guard = 0; guard < 100000000ull; guard++) {
    t->eval();
    if (t->res_valid) {
      bool last = keyop || t->res_last;
      if (n < max) {
        kvc_res_t &r = out[n];
        r.status = t->res_status;
        r.found = t->res_found;
        r.expired = t->res_expired;
        r.newkey = t->res_newkey;
        r.last = t->res_last;
        r.isint = t->res_isint;
        r.slot = t->res_slot;
        r.kptr = t->res_kptr;
        r.klen = t->res_klen;
        r.probes = t->res_probes;
        r.val = t->res_val;
        r.exp = t->res_exp;
        c->st.probes += r.probes;
      }
      n++;
      tick(c);
      if (last) break;
    } else {
      tick(c);
    }
  }
  uint64_t cyc = c->st.cycles - c0;
  if (cycles) *cycles = cyc;
  c->st.cmds[cmd->op % 7]++;
  c->st.cmd_cycles[cmd->op % 7] += cyc;
  return n < max ? n : max;
}

uint32_t kvc_keyslot(kvc_t *c, const uint8_t *key, uint32_t klen, uint32_t *crc, uint32_t *tag, uint64_t *cycles) {
  Vkvcard_top *t = c->top.get();
  uint64_t c0 = c->st.cycles;
  uint32_t nb = klen == 0 ? 1 : (klen + 7) / 8;
  for (uint32_t b = 0; b < nb; b++) {
    uint32_t n = klen - 8 * b > 8 ? 8 : klen - 8 * b;
    uint64_t w = 0;
    if (n) memcpy(&w, key + 8 * b, n);
    t->hs_valid = 1;
    t->hs_first = b == 0;
    t->hs_last = b + 1 == nb;
    t->hs_data = w;
    t->hs_nbytes = n;
    tick(c);
  }
  t->hs_valid = 0;
  t->eval();
  while (!t->hs_out_valid) tick(c);
  uint32_t slot = t->hs_slot;
  if (crc) *crc = t->hs_crc;
  if (tag) *tag = t->hs_tag;
  uint64_t cyc = c->st.cycles - c0;
  if (cycles) *cycles = cyc;
  c->st.keyslot_cmds++;
  c->st.keyslot_cycles += cyc;
  return slot;
}

void kvc_read_key(kvc_t *c, uint32_t kptr, uint32_t klen, uint8_t *out, uint64_t *cycles) {
  Vkvcard_top *t = c->top.get();
  uint64_t c0 = c->st.cycles;
  uint32_t nw = (klen + 7) / 8;
  for (uint32_t w = 0; w < nw; w++) {
    t->hr_re = 1;
    t->hr_addr = (kptr + w) & ((1u << KVC_KEY_AW) - 1);
    tick(c);
    uint64_t d = t->hr_data;
    uint32_t n = klen - 8 * w > 8 ? 8 : klen - 8 * w;
    memcpy(out + 8 * w, &d, n);
  }
  t->hr_re = 0;
  uint64_t cyc = c->st.cycles - c0;
  if (cycles) *cycles = cyc;
  c->st.heap_read_words += nw;
  c->st.heap_read_cycles += cyc;
}

void kvc_stats(kvc_t *c, kvc_stats_t *out) {
  *out = c->st;
  c->top->eval();
  out->live = c->top->live;
  out->tombs = c->top->tombs;
}
