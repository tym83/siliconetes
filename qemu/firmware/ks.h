/* kube-silicon boot ROM: board constants, unit register layout and helpers. */
#ifndef KS_H
#define KS_H

typedef unsigned char u8;
typedef unsigned short u16;
typedef unsigned int u32;
typedef unsigned long long u64;

/* board memory map (hw/riscv/kube_silicon.c in tym83/qemu-siliconetes) */
#define KS_UART0      0x10000000u
#define KS_ACLINT     0x02000000u
#define KS_MTIME      (KS_ACLINT + 0x4000u + 0x7ff8u)
#define KS_PLIC       0x0c000000u
#define KS_MSI        0x0c400000u   /* MSI doorbell: the target of every MSI and MSI-X message */
#define KS_RTC        0x10001000u   /* goldfish RTC, absent with -M kube-silicon,rtc=off */
#define KS_MTIMECMP   (KS_ACLINT + 0x4000u)
#define KS_MSI_IRQ    12
#define KS_PCIE_ECAM  0x30000000u
#define KS_PCIE_MMIO  0x40000000u
#define KS_TIMEBASE   10000000u
#define KS_PCIE_IRQ   32

/* MSI doorbell registers */
#define MSI_DOORBELL 0x00
#define MSI_PENDING  0x04
#define MSI_CLEAR    0x08
#define MSI_ENABLE   0x0c
#define MSI_COUNT    0x10
/* MSI vectors: units 0..15 in bus order, root port of slot N 16+N, card in slot N 24+N */
#define VEC_UNIT0 0
#define VEC_SLOT0 16
#define VEC_CARD0 24

/* PCI IDs (docs/qemu-machine.md) */
#define KS_VENDOR     0x4b53u
#define DEV_BOOT      0x0001
#define DEV_OSE       0x0002
#define DEV_EVT       0x0003
#define DEV_API       0x0004
#define DEV_ADMISSION 0x0005
#define DEV_RECONCILE 0x0006
#define DEV_SCHED     0x0007
#define DEV_SHA       0x0008

/* common unit register block in BAR0 */
#define U_MAGIC     0x000
#define U_UNIT      0x004
#define U_CAPS      0x008
#define U_CTRL      0x00c
#define U_STATUS    0x010
#define U_ERR       0x014
#define U_CYC_LO    0x018
#define U_CYC_HI    0x01c
#define U_CMD       0x020
#define U_ARG0      0x024
#define U_ARG1      0x028
#define U_ARG2      0x02c
#define U_ARG3      0x030
#define U_RES0      0x034
#define U_RES1      0x038
#define U_RES2      0x03c
#define U_LOG       0x040
#define U_TCYC_LO   0x044
#define U_TCYC_HI   0x048
#define U_CFG(n)    (0x100 + 4 * (n))
#define UNIT_MAGIC  0x3155534bu /* "KSU1" */
#define CAP_RTL     1u
#define CAP_WINDOW  2u
#define CTRL_ENABLE 1u
#define ST_ENABLED  1u
#define ST_BUSY     2u
#define ST_DONE     4u
#define ST_ERROR    8u
#define LOG_VALID   0x100u

/* boot controller (device 0x0001) */
#define B_CMD_POWER_ON    1
#define B_CMD_REPLAY_DONE 2
#define B_STATE      0x200
#define B_STEP       0x204
#define B_BOOT_ERR   0x208
#define B_SIG_ERR    0x20c
#define B_SIG_BLOCKS 0x210
#define B_BLANK      0x214
#define B_NSTEPS     0x218
#define B_DIGEST(i)  (0x220 + 4 * (i))
#define B_STEP_SEL   0x240
#define B_STEP_ID    0x244
#define B_STEP_CLO   0x248
#define B_STEP_CHI   0x24c
#define B_NVM        0x250
#define B_FW_WORDS   0x254
#define B_BD_WORDS   0x258
#define B_BANK       0x260 /* active NVM bank: 0 A, 1 B */
#define B_UPG_REQ    0x264 /* upgrade request from the host: 0 none, 1 bank A, 2 bank B; write to acknowledge */
#define B_BANKS      0x268 /* bit N: bank N holds an image */
#define B_CMD_SWITCH_BANK 3
#define BS_RUNNING 0
#define BS_REPLAY  1
#define BS_SERVING 2
#define BS_HALTED  3

/* object store engine (device 0x0002) */
#define O_CMD_REPLAY 1
#define O_CMD_DRAIN  2
#define O_REV_LO 0x200
#define O_REV_HI 0x204
#define O_KEYS   0x20c
#define O_CLOCK  0x210 /* wall clock, seconds since 1970 (from the RTC); 0: the machine has no clock */

/* card contract window at BAR0 + 0x1000 of every expansion card */
#define CARD_WIN      0x1000
#define C_MAGIC       0x000 /* "KSC1" */
#define C_CLASS       0x004
#define C_PHASES      0x008
#define C_STATE       0x00c /* 0 empty, 1 starting, 2 ready, 3 failed, 4 stopped */
#define C_EVENTS      0x010 /* events signalled with the card's MSI */
#define C_INFO        0x040 /* 64 bytes of text: what the card serves */
#define C_PH_NAME(i)  (0x100 + 0x40 * (i)) /* 48 bytes of name, NUL-padded */
#define C_PH_CLO(i)   (0x130 + 0x40 * (i))
#define C_PH_CHI(i)   (0x134 + 0x40 * (i))
#define C_PH_DELTA(i) (0x138 + 0x40 * (i))
#define CARD_MAGIC    0x3143534bu /* "KSC1" */

static inline u32 rd32(u32 a) { return *(volatile u32 *)a; }
static inline void wr32(u32 a, u32 v) { *(volatile u32 *)a = v; }
static inline u16 rd16(u32 a) { return *(volatile u16 *)a; }
static inline void wr16(u32 a, u16 v) { *(volatile u16 *)a = v; }
static inline u8 rd8(u32 a) { return *(volatile u8 *)a; }
static inline void wr8(u32 a, u8 v) { *(volatile u8 *)a = v; }

/* io.c */
void putc_(char c);
void puts_(const char *s);
void kprintf(const char *fmt, ...);
u64 mtime(void);
void print_vmtime(const char *what, u64 t0, u64 t1);
int streq(const char *a, const char *b);
int strneq(const char *a, const char *b, int n);

/* pcie.c */
struct pdev {
    u8 bus, dev, fn, type1;
    u16 vendor, device;
    u32 class_rev;
    u32 bar[6];
    u32 barsz[6];
    int slot;         /* root port: slot index, else -1 */
    u32 win_base, win_size;
    u8 secbus;
    u8 pcie_cap;
    int present;      /* root port: card present */
    int vec;          /* MSI/MSI-X vector, -1 without */
    u32 events;       /* card: events already logged */
};
#define MAX_PDEV 48
extern struct pdev pdevs[MAX_PDEV];
extern int npdev;
u32 cfg_rd32(int bus, int dev, int fn, int off);
u16 cfg_rd16(int bus, int dev, int fn, int off);
void cfg_wr32(int bus, int dev, int fn, int off, u32 v);
void cfg_wr16(int bus, int dev, int fn, int off, u16 v);
void pcie_enumerate(void);
struct pdev *pcie_find(u16 vendor, u16 device);
const char *unit_name(u16 device);
void hotplug_service(void);
void hotplug_arm(void);
int msi_config(struct pdev *p, int vec);
void card_event(int slot);
struct pdev *slot_card(int slot);

/* irq.c */
extern u32 irq_deferred;
extern u32 irq_msis, irq_wakeups, irq_watchdog;
void irq_init(void);
u32 irq_wait(u32 timeout_ms);
u32 probe_rd32(u32 addr, int *fault);
u32 trap(u32 mcause, u32 mepc);

#endif
