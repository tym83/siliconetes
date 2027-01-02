// Harness: clocks the Verilated netcard and exposes its programming port, header path,
// counter port and flow-log stream to the card firmware (Go, through cgo). The flow-log
// consumer is a DMA engine that is always ready and copies every record into a host ring.
// The caller serializes access.
#include "netcard.h"
#include "Vnetcard.h"
#include "verilated.h"
#include <deque>
#include <memory>

#ifndef NC_S
#error "build with the table parameters from the Makefile"
#endif

struct nc {
  std::unique_ptr<VerilatedContext> ctx;
  std::unique_ptr<Vnetcard> top;
  uint64_t cycles = 0;
  std::deque<nc_flow_t> flows;
  // results captured at the last edge
  std::deque<nc_res_t> res;
  std::deque<uint64_t> in_cycles;
};

static void tick(nc *c) {
  Vnetcard *t = c->top.get();
  bool pop = t->fl_valid && t->fl_ready;
  nc_flow_t f{};
  if (pop) {
    // fl_data = {src[153:122], dst[121:90], proto[89:82], sport[81:66], dport[65:50],
    //            verdict[49:48], backend IP[47:16], backend port[15:0]}
    const uint32_t *w = t->fl_data.data();
    auto bits = [&](int lo, int n) -> uint32_t {
      uint64_t v = 0;
      for (int i = 0; i < n; i++) {
        int b = lo + i;
        v |= (uint64_t)((w[b / 32] >> (b % 32)) & 1u) << i;
      }
      return (uint32_t)v;
    };
    f.bport = bits(0, 16); f.bip = bits(16, 32); f.verdict = bits(48, 2);
    f.dport = bits(50, 16); f.sport = bits(66, 16); f.proto = bits(82, 8);
    f.dst = bits(90, 32); f.src = bits(122, 32); f.cycle = c->cycles;
  }
  t->clk = 1;
  t->eval();
  t->clk = 0;
  t->eval();
  c->cycles++;
  if (pop) c->flows.push_back(f);
  if (t->out_valid && !t->rst) {
    nc_res_t r{};
    r.verdict = t->out_verdict; r.svc_hit = t->out_svc_hit; r.aff_hit = t->out_aff_hit;
    r.svc = t->out_svc; r.ep = t->out_ep; r.dst = t->out_dst; r.dport = t->out_dport;
    r.src_id = t->out_src_id; r.dst_id = t->out_dst_id; r.out_cycle = c->cycles;
    if (!c->in_cycles.empty()) { r.in_cycle = c->in_cycles.front(); c->in_cycles.pop_front(); }
    c->res.push_back(r);
  }
}

nc_t *nc_new(void) {
  nc *c = new nc;
  c->ctx = std::make_unique<VerilatedContext>();
  c->top = std::make_unique<Vnetcard>(c->ctx.get());
  Vnetcard *t = c->top.get();
  t->clk = 0; t->rst = 1; t->prog_valid = 0; t->hdr_valid = 0; t->fl_ready = 1; t->cnt_addr = 0;
  t->eval();
  for (int i = 0; i < 4; i++) tick(c);
  t->rst = 0;
  tick(c);
  c->res.clear();
  return c;
}

void nc_free(nc_t *c) { delete c; }

void nc_params(nc_params_t *p) {
  p->S = NC_S; p->E = NC_E; p->M = NC_M; p->A = NC_A; p->I = NC_I; p->R = NC_R;
  p->FL = NC_FL; p->PAW = NC_PAW; p->CAW = NC_CAW;
}

void nc_prog(nc_t *c, uint32_t tbl, uint32_t addr, const uint32_t data[3]) {
  Vnetcard *t = c->top.get();
  t->prog_valid = 1; t->prog_tbl = tbl; t->prog_addr = addr;
  t->prog_data[0] = data[0]; t->prog_data[1] = data[1]; t->prog_data[2] = data[2] & 0xFFFF;
  tick(c);
  t->prog_valid = 0;
}

int nc_run(nc_t *c, const nc_hdr_t *h, int n, uint16_t now, nc_res_t *out) {
  Vnetcard *t = c->top.get();
  c->res.clear();
  c->in_cycles.clear();
  t->now = now;
  for (int i = 0; i < n; i++) {
    t->hdr_valid = 1; t->hdr_src = h[i].src; t->hdr_dst = h[i].dst; t->hdr_proto = h[i].proto;
    t->hdr_sport = h[i].sport; t->hdr_dport = h[i].dport;
    c->in_cycles.push_back(c->cycles);   // the header is on the pins before this edge
    tick(c);
  }
  t->hdr_valid = 0;
  for (int guard = 0; (int)c->res.size() < n && guard < 64; guard++) tick(c);
  int k = 0;
  while (!c->res.empty() && k < n) { out[k++] = c->res.front(); c->res.pop_front(); }
  return k;
}

uint32_t nc_counter(nc_t *c, uint32_t addr) {
  Vnetcard *t = c->top.get();
  t->cnt_addr = addr;
  tick(c);
  return t->cnt_data;
}

int nc_flows(nc_t *c, nc_flow_t *out, int max) {
  // let the FIFO drain into the host ring
  for (int i = 0; i < NC_FL + 2 && c->top->fl_valid; i++) tick(c);
  int k = 0;
  while (!c->flows.empty() && k < max) { out[k++] = c->flows.front(); c->flows.pop_front(); }
  return k;
}

uint64_t nc_cycles(nc_t *c) { return c->cycles; }
