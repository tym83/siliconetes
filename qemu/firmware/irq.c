/* Interrupts of the boot core. The core keeps mstatus.MIE clear and never takes an interrupt
 * trap: it sleeps in wfi, which wakes when the PLIC raises the machine external interrupt, and
 * then claims the sources itself. Every unit, card and root port signals with MSI or MSI-X to the
 * board's doorbell (PLIC source 12), which latches the vector; INTx of the root ports (sources
 * 32..35) stays enabled as a fallback for hot-plug. A wait may carry a watchdog timeout on the
 * machine timer, and the wakeups it causes are counted separately, so the logs show that the
 * firmware was woken by MSI and not by polling. */
#include "ks.h"

#define PLIC_PRIO(s)  (KS_PLIC + 4 * (s))
#define PLIC_EN(w)    (KS_PLIC + 0x2000 + 4 * (w))
#define PLIC_THRESH   (KS_PLIC + 0x200000)
#define PLIC_CLAIM    (KS_PLIC + 0x200004)
#define MIP_MTIP      (1u << 7)
#define MIE_MTIE      (1u << 7)
#define MIE_MEIE      (1u << 11)

u32 irq_deferred;               /* vectors seen but not yet handled (and INTx as bit 31..28) */
u32 irq_msis, irq_wakeups, irq_watchdog;
static volatile int probing, probe_fault;

void irq_init(void)
{
    wr32(KS_MSI + MSI_CLEAR, 0xffffffffu);
    wr32(KS_MSI + MSI_ENABLE, 0xffffffffu);
    wr32(PLIC_PRIO(KS_MSI_IRQ), 1);
    for (int s = KS_PCIE_IRQ; s < KS_PCIE_IRQ + 4; s++)
        wr32(PLIC_PRIO(s), 1);
    wr32(PLIC_EN(0), 1u << KS_MSI_IRQ);
    wr32(PLIC_EN(1), 0xfu);
    wr32(PLIC_THRESH, 0);
    __asm__ volatile("csrc mstatus, %0" ::"r"(1u << 3));
    __asm__ volatile("csrs mie, %0" ::"r"(MIE_MEIE));
}

static void set_mtimecmp(u64 v)
{
    wr32(KS_MTIMECMP + 4, 0xffffffffu);
    wr32(KS_MTIMECMP, (u32)v);
    wr32(KS_MTIMECMP + 4, (u32)(v >> 32));
}

/* sleeps until an interrupt (or the watchdog, if timeout_ms) and returns the MSI vectors that
 * arrived; INTx of the root ports is reported as bits 28..31 of irq_deferred */
u32 irq_wait(u32 timeout_ms)
{
    if (timeout_ms) {
        set_mtimecmp(mtime() + (u64)timeout_ms * (KS_TIMEBASE / 1000));
        __asm__ volatile("csrs mie, %0" ::"r"(MIE_MTIE));
    }
    __asm__ volatile("wfi");
    irq_wakeups++;
    if (timeout_ms) {
        u32 mip;
        __asm__ volatile("csrr %0, mip" : "=r"(mip));
        if (mip & MIP_MTIP)
            irq_watchdog++;
        __asm__ volatile("csrc mie, %0" ::"r"(MIE_MTIE));
        set_mtimecmp(0xffffffffffffffffull);
    }
    u32 vec = 0, src;
    while ((src = rd32(PLIC_CLAIM)) != 0) {
        if (src == KS_MSI_IRQ) {
            u32 p = rd32(KS_MSI + MSI_PENDING);
            wr32(KS_MSI + MSI_CLEAR, p);
            vec |= p;
            for (u32 b = p; b; b &= b - 1)
                irq_msis++;
        } else if (src >= KS_PCIE_IRQ && src < KS_PCIE_IRQ + 4) {
            irq_deferred |= 1u << (28 + src - KS_PCIE_IRQ);
        }
        wr32(PLIC_CLAIM, src);
    }
    irq_deferred |= vec;
    return vec;
}

/* reads a word that may not exist: a load access fault is caught by trap() */
extern u32 probe_lw(u32 addr);
u32 probe_rd32(u32 addr, int *fault)
{
    probing = 1;
    probe_fault = 0;
    u32 v = probe_lw(addr);
    probing = 0;
    *fault = probe_fault;
    return v;
}

/* exceptions only (interrupts are never taken as traps); returns the mepc to resume at */
u32 trap(u32 mcause, u32 mepc)
{
    if (mcause == 5 && probing) { /* load access fault of probe_lw: skip its 4-byte load */
        probe_fault = 1;
        return mepc + 4;
    }
    kprintf("[fw] unexpected trap mcause %08x mepc %08x\n", mcause, mepc);
    for (;;)
        __asm__ volatile("wfi");
}
