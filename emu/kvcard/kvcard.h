// C interface of the emulated Valkey card datapath (Verilated rtl/kvcard).
// One call is one command descriptor and its completions, which is the shape
// the card keeps when it becomes a vfio-user PCIe device: a submission queue of
// kvc_cmd_t plus key bytes, a completion queue of kvc_res_t.
#ifndef SILICONETES_KVCARD_H
#define SILICONETES_KVCARD_H
#include <stdint.h>
#ifdef __cplusplus
extern "C" {
#endif

#define KVC_SLOT_AW 18
#define KVC_KEY_AW 20
#define KVC_MAX_KEY 4096

enum { KVC_GET = 0, KVC_SET = 1, KVC_DEL = 2, KVC_INCR = 3, KVC_EXPIRE = 4, KVC_SCAN = 5, KVC_FLUSH = 6 };

typedef struct kvc kvc_t;

typedef struct {
  uint32_t op, flags, isint;
  uint64_t val;        // value handle or signed integer (two's complement)
  uint64_t exp, now;   // milliseconds, 48 bits
  uint32_t kptr;       // key heap word address for a new key
  uint32_t cursor, count;
} kvc_cmd_t;

typedef struct {
  uint32_t status, found, expired, newkey, last, isint;
  uint32_t slot, kptr, klen, probes;
  uint64_t val, exp;
} kvc_res_t;

typedef struct {
  uint64_t cycles;                // all clocks since power-on
  uint64_t cmds[7], cmd_cycles[7];
  uint64_t probes, key_bytes, keyslot_cmds, keyslot_cycles, heap_read_words, heap_read_cycles;
  uint32_t live, tombs;
} kvc_stats_t;

kvc_t *kvc_new(uint32_t seed);
void kvc_free(kvc_t *c);
// run one command; key commands stream key[0..klen). Returns the number of
// results written to out (at most max; SCAN may produce up to count+1) and
// the clocks from presenting the command to taking its last result.
int kvc_exec(kvc_t *c, const kvc_cmd_t *cmd, const uint8_t *key, uint32_t klen, kvc_res_t *out, int max,
             uint64_t *cycles);
// Redis Cluster hash slot of key on crc16_slot
uint32_t kvc_keyslot(kvc_t *c, const uint8_t *key, uint32_t klen, uint32_t *crc, uint32_t *tag, uint64_t *cycles);
// read klen key bytes at key heap word address kptr
void kvc_read_key(kvc_t *c, uint32_t kptr, uint32_t klen, uint8_t *out, uint64_t *cycles);
void kvc_stats(kvc_t *c, kvc_stats_t *out);

#ifdef __cplusplus
}
#endif
#endif
