// C interface of the emulated PostgreSQL card datapath (Verilated rtl/pgcard).
#ifndef SILICONETES_PGCARD_H
#define SILICONETES_PGCARD_H
#include <stdint.h>
#ifdef __cplusplus
extern "C" {
#endif

#define PGC_NXIP 8
#define PGC_NTERM 4
#define PGC_PAGE_WORDS 1024

typedef struct pgc pgc_t;

typedef struct {
  uint32_t xmin, xmax, xcnt, overflow, cur_xid, cur_cid;
  uint32_t xip[PGC_NXIP];
} pgc_snap_t;

typedef struct {
  uint32_t n;                       // 0..PGC_NTERM
  uint32_t off[PGC_NTERM];          // byte offset from t_hoff
  uint32_t w8[PGC_NTERM];           // 1 = int8
  uint32_t op[PGC_NTERM];           // 0 =, 1 <>, 2 <, 3 <=, 4 >, 5 >=
  int64_t  val[PGC_NTERM];
} pgc_pred_t;

typedef struct {
  uint16_t off;
  uint8_t  kind, res;               // kind: 0 match, 1 clog, 2 slow, 3 predicate recheck
  uint32_t xid;
} pgc_out_t;

typedef struct {
  uint64_t cycles, dma_cycles, scan_cycles, crc_cycles;
  uint64_t pages_loaded, scans, tuples, outputs, crc_bytes, crc_msgs;
} pgc_stats_t;

pgc_t *pgc_new(void);
void pgc_free(pgc_t *c);
// DMA a whole 8 KB page into the page buffer; returns the clocks spent
uint64_t pgc_load_page(pgc_t *c, const uint8_t *page);
// write one 64-bit word of the page buffer (hint bit write-back)
void pgc_write_word(pgc_t *c, uint32_t addr, uint64_t w);
// scan line pointers first..last of the loaded page; returns the number of outputs
// (at most max), the clocks from start to done and the LP_NORMAL tuples examined
int pgc_scan(pgc_t *c, const pgc_snap_t *s, const pgc_pred_t *p, uint16_t first, uint16_t last,
             pgc_out_t *out, int max, uint64_t *cycles, uint32_t *ntup);
// CRC-32C of one message; *cycles gets the clocks spent
uint32_t pgc_crc32c(pgc_t *c, const uint8_t *data, uint32_t len, uint64_t *cycles);
void pgc_stats(pgc_t *c, pgc_stats_t *out);

#ifdef __cplusplus
}
#endif
#endif
