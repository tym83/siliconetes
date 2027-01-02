// C interface of the emulated GitOps card: Verilated sha1_core (git object verification),
// yaml_lexer (manifest tokenizer) and reconciler (desired/observed diff engine).
#ifndef SILICONETES_GITOPS_H
#define SILICONETES_GITOPS_H
#include <stdint.h>
#ifdef __cplusplus
extern "C" {
#endif

typedef struct gcard gcard_t;

typedef struct { uint8_t type, style; uint32_t off, len; } gtok_t;
typedef struct { uint8_t op; uint32_t key, spec, arg; } gact_t;

gcard_t *gcard_new(void);
void     gcard_free(gcard_t *g);
// SHA-1 of a message (the harness pads it into 512-bit blocks); returns cycles spent in the core.
uint64_t gcard_sha1(gcard_t *g, const uint8_t *msg, uint64_t len, uint8_t out[20]);
// Tokenizes a YAML stream; returns the number of tokens written (up to cap), cycles in *cycles.
uint32_t gcard_lex(gcard_t *g, const uint8_t *buf, uint32_t len, gtok_t *out, uint32_t cap, uint64_t *cycles);
// Reconciler table entry write (tbl 0 desired, 1 observed).
void     gcard_recon_write(gcard_t *g, int tbl, uint32_t idx, int vld, uint32_t key, uint32_t spec, uint32_t rep);
// Kicks one pass; returns the number of actions (up to cap), pass cycles in *cycles.
uint32_t gcard_recon_pass(gcard_t *g, gact_t *out, uint32_t cap, uint64_t *cycles);
uint32_t gcard_recon_entries(void);

#ifdef __cplusplus
}
#endif
#endif
