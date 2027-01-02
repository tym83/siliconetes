// Harness of the boot sequencer: clock, power-good, the object-memory SRAM for BIST, the NVM word port
// with a fixed latency, the OTP fuses, and the replay handshake with the object store.
#include "boot.h"
#include "Vboot_ctrl.h"
#include "verilated.h"
#include "verilated_vcd_c.h"
#include <cstring>
#include <string>
#include <vector>

double sc_time_stamp() { return 0; }

struct boot {
  VerilatedContext ctx;
  Vboot_ctrl *top;
  VerilatedVcdC *vcd = nullptr;
  std::vector<uint32_t> nvm;
  std::vector<uint8_t> sram;
  int32_t fault;
  uint32_t nvm_lat;
  uint64_t cyc = 0;
  // NVM pipeline: one request outstanding
  bool nvm_busy = false;
  uint32_t nvm_addr = 0, nvm_left = 0;
  // SRAM read data register (1-cycle latency)
  uint8_t sram_q = 0;
  std::string con;
  std::vector<boot_step_t> steps;
  uint32_t last_step = 0xffffffff;
  bool replay_pending = false;
  uint64_t replay_left = 0;
  int replay_err = 0;
  bool replay_announced = false;
};

static void eval_low(boot *b) {
  b->top->clk = 0;
  b->top->eval();
  if (b->vcd) b->vcd->dump(b->cyc * 10);
}

static void tick(boot *b) {
  Vboot_ctrl *t = b->top;
  // sample outputs before the edge and drive inputs for this cycle
  bool req = t->nvm_req_valid;
  uint32_t raddr = t->nvm_req_addr;
  bool sen = t->sram_en, swe = t->sram_we;
  uint32_t saddr = t->sram_addr;
  uint8_t swd = t->sram_wdata;
  bool conv = t->con_valid;
  uint8_t cond = t->con_data;

  t->clk = 1;
  t->eval();
  if (b->vcd) b->vcd->dump(b->cyc * 10 + 5);
  b->cyc++;

  // console: con_ready is held high, a byte moves on every cycle with con_valid
  if (conv) b->con.push_back((char)cond);
  // SRAM, 1-cycle read latency
  if (sen) {
    if (saddr < b->sram.size()) {
      if (swe) b->sram[saddr] = swd;
      uint8_t q = b->sram[saddr];
      if ((int32_t)saddr == b->fault) q = 0;
      b->sram_q = q;
    }
  }
  t->sram_rdata = b->sram_q;
  // NVM
  t->nvm_rsp_valid = 0;
  if (b->nvm_busy) {
    if (b->nvm_left == 0) {
      t->nvm_rsp_valid = 1;
      t->nvm_rsp_data = b->nvm_addr < b->nvm.size() ? b->nvm[b->nvm_addr] : 0;
      b->nvm_busy = false;
    } else {
      b->nvm_left--;
    }
  } else if (req) {
    b->nvm_busy = true;
    b->nvm_addr = raddr;
    b->nvm_left = b->nvm_lat;
  }
  t->nvm_req_ready = !b->nvm_busy;
  // replay handshake
  t->ose_replay_done = 0;
  t->ose_replay_err = 0;
  if (b->replay_pending) {
    if (b->replay_left == 0) {
      if (b->replay_err) t->ose_replay_err = 1; else t->ose_replay_done = 1;
      b->replay_pending = false;
    } else {
      b->replay_left--;
    }
  }
  if (t->boot_step != b->last_step) {
    b->last_step = t->boot_step;
    b->steps.push_back({b->cyc, (uint32_t)t->boot_step});
  }
  eval_low(b);
}

boot_t *boot_new(const uint32_t *nvm, uint32_t nvm_words, int nvm_present, uint32_t nvm_lat,
                 const uint8_t otp_ref[32], const uint8_t otp_pk_i[16], int otp_blank_ok,
                 int32_t sram_fault_addr) {
  boot *b = new boot();
  b->top = new Vboot_ctrl(&b->ctx);
  b->nvm.assign(nvm, nvm + nvm_words);
  b->sram.assign(1u << BOOT_SRAM_AW, 0);
  b->fault = sram_fault_addr;
  b->nvm_lat = nvm_lat;
  Vboot_ctrl *t = b->top;
  for (int i = 0; i < 8; i++) {
    // otp_ref[0] is the most significant byte of the digest
    uint32_t w = 0;
    for (int k = 0; k < 4; k++) w = (w << 8) | otp_ref[(7 - i) * 4 + k];
    t->otp_ref[i] = w;
  }
  for (int i = 0; i < 4; i++) {
    uint32_t w = 0;
    for (int k = 0; k < 4; k++) w = (w << 8) | otp_pk_i[(3 - i) * 4 + k];
    t->otp_pk_i[i] = w;
  }
  t->otp_blank_ok = otp_blank_ok;
  t->nvm_present = nvm_present;
  t->nvm_req_ready = 1;
  t->con_ready = 1;
  t->pwr_good = 0;
  t->rst = 1;
  eval_low(b);
  for (int i = 0; i < 4; i++) tick(b);
  t->rst = 0;
  t->pwr_good = 1;
  eval_low(b);
  return b;
}

void boot_free(boot_t *b) {
  if (b->vcd) { b->vcd->close(); delete b->vcd; }
  b->top->final();
  delete b->top;
  delete b;
}

int boot_run(boot_t *b, uint64_t max_cycles) {
  for (uint64_t i = 0; i < max_cycles; i++) {
    tick(b);
    Vboot_ctrl *t = b->top;
    if (t->halted) { for (int k = 0; k < 4096 && t->con_valid; k++) tick(b); return BOOT_HALTED; }
    if (t->serving) { for (int k = 0; k < 4096 && t->con_valid; k++) tick(b); return BOOT_SERVING; }
    if (t->ose_replay_req && !b->replay_pending && !b->replay_announced) {
      b->replay_announced = true;
      return BOOT_REPLAY;
    }
  }
  return BOOT_RUNNING;
}

void boot_replay_done(boot_t *b, uint64_t cycles, int err) {
  b->replay_pending = true;
  b->replay_left = cycles;
  b->replay_err = err;
}

uint64_t boot_cycles(boot_t *b) { return b->cyc; }
uint32_t boot_err(boot_t *b) { return b->top->boot_err; }
uint32_t boot_replay_blank(boot_t *b) { return b->top->ose_replay_blank; }
uint32_t boot_sig_err(boot_t *b) { return b->top->sig_err; }
uint32_t boot_sig_blocks(boot_t *b) { return b->top->sig_blocks; }

void boot_digest(boot_t *b, uint8_t out[32]) {
  for (int i = 0; i < 8; i++) {
    uint32_t w = b->top->meas_digest[7 - i];
    for (int k = 0; k < 4; k++) out[i * 4 + k] = (uint8_t)(w >> (24 - 8 * k));
  }
}

uint32_t boot_console(boot_t *b, char *buf, uint32_t cap) {
  uint32_t n = b->con.size() < cap ? (uint32_t)b->con.size() : cap;
  memcpy(buf, b->con.data(), n);
  return n;
}

uint32_t boot_steps(boot_t *b, boot_step_t *out, uint32_t cap) {
  uint32_t n = b->steps.size() < cap ? (uint32_t)b->steps.size() : cap;
  memcpy(out, b->steps.data(), n * sizeof(boot_step_t));
  return n;
}

int boot_trace_open(boot_t *b, const char *path) {
  Verilated::traceEverOn(true);
  b->vcd = new VerilatedVcdC;
  b->top->trace(b->vcd, 99);
  b->vcd->open(path);
  return b->vcd->isOpen() ? 0 : -1;
}
