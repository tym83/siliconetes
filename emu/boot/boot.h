// C interface of the emulated boot sequencer (Verilated rtl/boot/boot_ctrl.sv + rtl/sha256/sha256_core.sv).
#ifndef SILICONETES_BOOT_H
#define SILICONETES_BOOT_H
#include <stdint.h>
#ifdef __cplusplus
extern "C" {
#endif

typedef struct boot boot_t;

enum { BOOT_RUNNING = 0, BOOT_REPLAY = 1, BOOT_SERVING = 2, BOOT_HALTED = 3 };

typedef struct {
  uint64_t cycle;      // cycle at which the step was entered
  uint32_t step;       // boot_step value
} boot_step_t;

// nvm: image words (magic, lengths, firmware, bundle); nvm_present=0 models a machine without storage.
// sram_fault_addr >= 0 makes one SRAM word of the object memory stuck at zero.
boot_t  *boot_new(const uint32_t *nvm, uint32_t nvm_words, int nvm_present, uint32_t nvm_lat,
                  const uint8_t otp_ref[32], int otp_blank_ok, int32_t sram_fault_addr);
void     boot_free(boot_t *b);
// Runs until the sequencer requests the object log replay, serves, or halts (or max_cycles pass).
int      boot_run(boot_t *b, uint64_t max_cycles);
// Completes the replay: the object store took `cycles` cycles and reported err.
void     boot_replay_done(boot_t *b, uint64_t cycles, int err);
uint64_t boot_cycles(boot_t *b);
uint32_t boot_err(boot_t *b);
uint32_t boot_replay_blank(boot_t *b);
void     boot_digest(boot_t *b, uint8_t out[32]);
// Console bytes written so far (not NUL-terminated); returns the length.
uint32_t boot_console(boot_t *b, char *buf, uint32_t cap);
uint32_t boot_steps(boot_t *b, boot_step_t *out, uint32_t cap);
int      boot_trace_open(boot_t *b, const char *path);

#ifdef __cplusplus
}
#endif
#endif
