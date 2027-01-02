// C interface of the emulated expansion slot of one node: Verilated xbus + gpu_card + evt_fabric
// (emu/dev/devslot_top.sv), clocked cycle by cycle. Every call advances the clock; the caller
// serializes access.
#ifndef SILICONETES_DEV_H
#define SILICONETES_DEV_H
#include <stdint.h>
#ifdef __cplusplus
extern "C" {
#endif

typedef struct dev devslot_t;

// Trace event kinds, recorded by the harness on the cycle the signal changes.
enum {
  DEV_EV_PRSNT = 1,   // slot 0 PRSNT# changed, value = prsnt_n
  DEV_EV_PRESENT = 2, // debounced presence changed
  DEV_EV_LTSSM = 3,   // LTSSM state: 0 Detect, 1 Polling, 2 Configuration, 3 L0, 4 Recovery
  DEV_EV_LINK = 4,    // link_up changed
  DEV_EV_CFGREQ = 5,  // configuration request accepted by the card, value = running count
  DEV_EV_DESC = 6,    // descriptor beat taken, value = beat data
  DEV_EV_IRQ = 7,     // irq_cpu changed
  DEV_EV_FAULT = 8,   // gpu fault_irq changed
  DEV_EV_INJECT = 9,  // fault-injection pulse, value = op << 16 | arg
  DEV_EV_ATTACH = 10, // attached mask changed
  DEV_EV_DESCV = 11   // desc_valid changed (a descriptor record is offered)
};

typedef struct {
  uint64_t cycle;
  uint32_t kind, value;
} dev_event_t;

typedef struct {
  uint64_t cycle;
  uint32_t ltssm, present, link_up, attached, prsnt_n, irq_cpu, fault_irq, xid, desc_valid;
} dev_status_t;

devslot_t *dev_new(void);
void dev_free(devslot_t *d);
void dev_reset(devslot_t *d);
// run n cycles; returns early (cycles actually run) when stop_on_irq and irq_cpu is high
uint64_t dev_step(devslot_t *d, uint64_t n, int stop_on_irq);
void dev_status(devslot_t *d, dev_status_t *out);
// one-cycle fault-injection pulse on the GPU card
void dev_inject(devslot_t *d, uint32_t op, uint32_t arg);
// configuration request through the firmware port; returns rsp_err, data in *rdata
int dev_cfg(devslot_t *d, uint32_t slot, int wr, uint32_t addr, uint32_t wdata, uint32_t *rdata);
// program one BAR window
void dev_window(devslot_t *d, uint32_t slot, uint32_t bar, int en, uint32_t base, uint32_t limit);
// memory request through the window port; returns rsp_err
int dev_mm(devslot_t *d, int wr, uint32_t addr, uint32_t wdata, uint32_t *rdata);
// event fabric register access; returns read data
uint32_t dev_evt(devslot_t *d, int wr, uint32_t addr, uint32_t wdata);
// take one descriptor record (all beats up to desc_last); returns the beat count, 0 if none
int dev_desc(devslot_t *d, uint32_t *beats, int max);
// drain the trace event buffer
int dev_events(devslot_t *d, dev_event_t *out, int max);

#ifdef __cplusplus
}
#endif
#endif
