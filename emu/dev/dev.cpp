// Harness: clocks the Verilated devslot_top (xbus + gpu_card + evt_fabric) and gives the firmware
// transaction-level access to its ports. Signal changes on slot 0 are recorded with their cycle.
#include "dev.h"
#include "Vdevslot_top.h"
#include "verilated.h"
#include <memory>
#include <vector>

struct dev {
  std::unique_ptr<VerilatedContext> ctx;
  std::unique_ptr<Vdevslot_top> top;
  uint64_t cycle = 0;
  uint32_t cfgreqs = 0;
  dev_status_t last{};
  std::vector<dev_event_t> ev;
};

static void rec(dev *d, uint32_t kind, uint32_t value) {
  if (d->ev.size() < (1u << 20)) d->ev.push_back({d->cycle, kind, value});
}

// observe outputs after an edge and record changes
static void observe(dev *d) {
  Vdevslot_top *t = d->top.get();
  dev_status_t &l = d->last;
  if (t->slot0_prsnt_n != l.prsnt_n) rec(d, DEV_EV_PRSNT, l.prsnt_n = t->slot0_prsnt_n);
  if (t->slot0_present != l.present) rec(d, DEV_EV_PRESENT, l.present = t->slot0_present);
  if (t->slot0_state != l.ltssm) rec(d, DEV_EV_LTSSM, l.ltssm = t->slot0_state);
  if (t->slot0_link_up != l.link_up) rec(d, DEV_EV_LINK, l.link_up = t->slot0_link_up);
  if (t->attached != l.attached) rec(d, DEV_EV_ATTACH, l.attached = t->attached);
  if (t->irq_cpu != l.irq_cpu) rec(d, DEV_EV_IRQ, l.irq_cpu = t->irq_cpu);
  if (t->gpu_fault_irq != l.fault_irq) rec(d, DEV_EV_FAULT, l.fault_irq = t->gpu_fault_irq);
  if (t->desc_valid != l.desc_valid) rec(d, DEV_EV_DESCV, l.desc_valid = t->desc_valid);
}

// one rising edge; handshakes that complete at this edge are sampled by the caller before it
static void edge(dev *d) {
  Vdevslot_top *t = d->top.get();
  if (t->slot0_cfg_req) rec(d, DEV_EV_CFGREQ, ++d->cfgreqs);
  t->clk = 1;
  t->eval();
  t->clk = 0;
  t->eval();
  d->cycle++;
  observe(d);
}

static void idle_inputs(Vdevslot_top *t) {
  t->fi_valid = 0; t->sw_valid = 0; t->win_we = 0; t->mm_valid = 0; t->desc_ready = 0;
  t->evt_valid = 0; t->evt_wr = 0;
}

extern "C" {

devslot_t *dev_new(void) {
  dev *d = new dev;
  d->ctx.reset(new VerilatedContext);
  d->top.reset(new Vdevslot_top(d->ctx.get()));
  d->last.prsnt_n = 1;
  dev_reset(d);
  return d;
}

void dev_free(devslot_t *d) {
  d->top->final();
  delete d;
}

void dev_reset(devslot_t *d) {
  Vdevslot_top *t = d->top.get();
  idle_inputs(t);
  t->rst = 1;
  for (int i = 0; i < 4; i++) edge(d);
  t->rst = 0;
  t->eval();
  d->ev.clear();
}

uint64_t dev_step(devslot_t *d, uint64_t n, int stop_on_irq) {
  Vdevslot_top *t = d->top.get();
  idle_inputs(t);
  for (uint64_t i = 0; i < n; i++) {
    if (stop_on_irq && t->irq_cpu) return i;
    edge(d);
  }
  return n;
}

void dev_status(devslot_t *d, dev_status_t *out) {
  Vdevslot_top *t = d->top.get();
  out->cycle = d->cycle;
  out->ltssm = t->slot0_state;
  out->present = t->slot0_present;
  out->link_up = t->slot0_link_up;
  out->attached = t->attached;
  out->prsnt_n = t->slot0_prsnt_n;
  out->irq_cpu = t->irq_cpu;
  out->fault_irq = t->gpu_fault_irq;
  out->xid = t->gpu_xid;
  out->desc_valid = t->desc_valid;
}

void dev_inject(devslot_t *d, uint32_t op, uint32_t arg) {
  Vdevslot_top *t = d->top.get();
  idle_inputs(t);
  t->fi_valid = 1; t->fi_op = op & 7; t->fi_arg = arg & 0xFFFF;
  rec(d, DEV_EV_INJECT, (op << 16) | (arg & 0xFFFF));
  edge(d);
  t->fi_valid = 0;
}

int dev_cfg(devslot_t *d, uint32_t slot, int wr, uint32_t addr, uint32_t wdata, uint32_t *rdata) {
  Vdevslot_top *t = d->top.get();
  idle_inputs(t);
  t->sw_valid = 1; t->sw_slot = slot & 3; t->sw_wr = wr ? 1 : 0; t->sw_addr = addr & 0xFF;
  t->sw_wdata = wdata;
  t->eval();
  for (int guard = 0; guard < 100000; guard++) {
    bool took = t->sw_ready;
    edge(d);
    if (took) { t->sw_valid = 0; break; }
  }
  for (int guard = 0; guard < 100000 && !t->sw_rvalid; guard++) edge(d);
  if (rdata) *rdata = t->rsp_data;
  int err = t->rsp_err;
  edge(d);  // the completion pulse ends
  return err;
}

void dev_window(devslot_t *d, uint32_t slot, uint32_t bar, int en, uint32_t base, uint32_t limit) {
  Vdevslot_top *t = d->top.get();
  idle_inputs(t);
  t->win_we = 1; t->win_slot = slot & 3; t->win_bar = bar & 1; t->win_en = en ? 1 : 0;
  t->win_base = base & 0xFFF; t->win_limit = limit & 0xFFF;
  edge(d);
  t->win_we = 0;
}

int dev_mm(devslot_t *d, int wr, uint32_t addr, uint32_t wdata, uint32_t *rdata) {
  Vdevslot_top *t = d->top.get();
  idle_inputs(t);
  t->mm_valid = 1; t->mm_wr = wr ? 1 : 0; t->mm_addr = addr; t->mm_wdata = wdata;
  t->eval();
  for (int guard = 0; guard < 100000; guard++) {
    bool took = t->mm_ready;
    edge(d);
    if (took) { t->mm_valid = 0; break; }
  }
  for (int guard = 0; guard < 100000 && !t->mm_rvalid; guard++) edge(d);
  if (rdata) *rdata = t->rsp_data;
  int err = t->rsp_err;
  edge(d);
  return err;
}

uint32_t dev_evt(devslot_t *d, int wr, uint32_t addr, uint32_t wdata) {
  Vdevslot_top *t = d->top.get();
  idle_inputs(t);
  t->evt_valid = 1; t->evt_wr = wr ? 1 : 0; t->evt_addr = addr & 0xFF; t->evt_wdata = wdata;
  edge(d);
  t->evt_valid = 0; t->evt_wr = 0;
  t->eval();
  uint32_t r = 0;
  if (!wr) {
    for (int guard = 0; guard < 16 && !t->evt_rvalid; guard++) edge(d);
    r = t->evt_rdata;
  }
  edge(d);
  return r;
}

int dev_desc(devslot_t *d, uint32_t *beats, int max) {
  Vdevslot_top *t = d->top.get();
  idle_inputs(t);
  int n = 0;
  if (!t->desc_valid) return 0;
  t->desc_ready = 1;
  t->eval();
  for (int guard = 0; guard < 100000; guard++) {
    if (t->desc_valid) {
      uint32_t data = t->desc_data;
      bool last = t->desc_last;
      if (n < max) beats[n] = data;
      n++;
      rec(d, DEV_EV_DESC, data);
      edge(d);
      if (last) break;
    } else {
      edge(d);
    }
  }
  t->desc_ready = 0;
  t->eval();
  return n;
}

int dev_events(devslot_t *d, dev_event_t *out, int max) {
  int n = (int)d->ev.size() < max ? (int)d->ev.size() : max;
  for (int i = 0; i < n; i++) out[i] = d->ev[i];
  d->ev.erase(d->ev.begin(), d->ev.begin() + n);
  return n;
}

}  // extern "C"
