// C interface of the emulated cluster network card (Verilated rtl/netcard).
#ifndef SILICONETES_NETCARD_H
#define SILICONETES_NETCARD_H
#include <stdint.h>
#ifdef __cplusplus
extern "C" {
#endif

typedef struct nc nc_t;

// Table sizes the library was Verilated with (see Makefile).
typedef struct {
  uint32_t S, E, M, A, I, R, FL, PAW, CAW;
} nc_params_t;

typedef struct {
  uint32_t src, dst;          // IPv4, host byte order (a.b.c.d = a<<24 | ...)
  uint16_t sport, dport;
  uint8_t  proto;
} nc_hdr_t;

typedef struct {
  uint8_t  verdict;           // 0 forward, 1 drop (policy), 2 drop (no backend)
  uint8_t  svc_hit, aff_hit;
  uint32_t svc, ep;
  uint32_t dst;               // after DNAT
  uint16_t dport;
  uint16_t src_id, dst_id;
  uint64_t in_cycle, out_cycle;
} nc_res_t;

// One flow-log record as the card's DMA engine copied it from fl_data.
typedef struct {
  uint32_t src, dst;
  uint16_t sport, dport;
  uint8_t  proto, verdict;
  uint32_t bip;
  uint16_t bport;
  uint64_t cycle;
} nc_flow_t;

nc_t *nc_new(void);
void nc_free(nc_t *c);
void nc_params(nc_params_t *p);
// One table write (one clock). data holds prog_data[79:0] as three 32-bit words, low word first.
void nc_prog(nc_t *c, uint32_t tbl, uint32_t addr, const uint32_t data[3]);
// Sends n headers back to back (one per clock) and clocks until all n results are out.
// Returns the number of results written to out.
int nc_run(nc_t *c, const nc_hdr_t *h, int n, uint16_t now, nc_res_t *out);
// Reads one counter through the counter port (two clocks: address, then registered data).
uint32_t nc_counter(nc_t *c, uint32_t addr);
// Moves up to max buffered flow-log records into out; returns how many.
int nc_flows(nc_t *c, nc_flow_t *out, int max);
uint64_t nc_cycles(nc_t *c);

#ifdef __cplusplus
}
#endif
#endif
