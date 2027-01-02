/* kube-silicon boot ROM. The core has no MMU and runs no operating system. It enumerates the
 * units, drives the boot controller (Verilated boot_ctrl with LMS verification) through BIST,
 * MEASURE with the signature check and REPLAY, writes the unit configuration from the signed
 * image manifest, enables the units and then only waits for interrupts: hot-plug events of the
 * expansion slots are logged, everything else is done by the units. */
#include "ks.h"

#define FW_VERSION "0.1.0"

static struct pdev *boot_unit, *ose_unit;

static const char *step_name(u32 s)
{
    static const char *n[] = {"POWER", "IO", "MEM", "BIST", "MEASURE", "REPLAY", "CPU", "SERVING"};
    if (s < 8)
        return n[s];
    return s == 15 ? "HALTED" : "?";
}

static const char *err_name(u32 e)
{
    static const char *n[] = {"", "BIST FAIL", "NVM NONE", "IMAGE BAD", "NVM TIMEOUT", "HASH BAD",
                              "REPLAY FAIL", "REPLAY TIMEOUT", "SIG BAD"};
    return e < 9 ? n[e] : "?";
}

static u32 ureg(struct pdev *u, u32 off) { return rd32(u->bar[0] + off); }
static void uwr(struct pdev *u, u32 off, u32 v) { wr32(u->bar[0] + off, v); }
static u64 ucycles(struct pdev *u) { return ((u64)ureg(u, U_CYC_HI) << 32) | ureg(u, U_CYC_LO); }

/* forwards the console bytes the Verilated boot sequencer sent to its UART port */
static void drain_rtl_console(void)
{
    if (!boot_unit)
        return;
    for (;;) {
        u32 v = ureg(boot_unit, U_LOG);
        if (!(v & LOG_VALID))
            return;
        char c = (char)(v & 0xff);
        if (c != '\r')
            putc_(c);
    }
}

static void wait_idle(struct pdev *u)
{
    while (ureg(u, U_STATUS) & ST_BUSY)
        drain_rtl_console();
    drain_rtl_console();
}

/* ---- manifest: spec.units.<unit>.cfgN: value in the signed bundle ---- */

static u16 unit_by_name(const char *s, int n)
{
    static const struct { const char *name; u16 dev; } t[] = {
        {"boot", DEV_BOOT}, {"ose", DEV_OSE}, {"evt", DEV_EVT}, {"api", DEV_API},
        {"admission", DEV_ADMISSION}, {"reconcile", DEV_RECONCILE}, {"scheduler", DEV_SCHED},
        {"sha", DEV_SHA}};
    for (unsigned i = 0; i < sizeof(t) / sizeof(t[0]); i++) {
        int k = 0;
        while (k < n && t[i].name[k] == s[k])
            k++;
        if (k == n && !t[i].name[k])
            return t[i].dev;
    }
    return 0;
}

static u32 parse_num(const char *s, int n)
{
    u32 v = 0;
    int i = 0, base = 10;
    if (n > 2 && s[0] == '0' && (s[1] == 'x' || s[1] == 'X')) {
        base = 16;
        i = 2;
    }
    for (; i < n; i++) {
        char c = s[i];
        int d = c >= '0' && c <= '9' ? c - '0' : c >= 'a' && c <= 'f' ? c - 'a' + 10 : c >= 'A' && c <= 'F' ? c - 'A' + 10 : -1;
        if (d < 0 || d >= base)
            break;
        v = v * (u32)base + (u32)d;
    }
    return v;
}

/* the bundle sits in the NVM image window (BAR1 of the boot controller) after the header and the
 * firmware; the controller has verified its LMS signature before the firmware reads it */
static int apply_manifest(void)
{
    u32 fw_words = ureg(boot_unit, B_FW_WORDS), bd_words = ureg(boot_unit, B_BD_WORDS);
    if (!boot_unit->barsz[1] || !bd_words) {
        kprintf("[fw] manifest: no bundle in NVM (blank machine), units keep their reset configuration\n");
        return 0;
    }
    u32 base = boot_unit->bar[1] + 8 + 4 * fw_words;
    u32 len = 4 * bd_words;
    char line[128];
    int in_units = 0, writes = 0;
    u16 cur = 0;
    struct pdev *curdev = 0;
    u32 pos = 0;
    kprintf("[fw] manifest: %u bytes of signed bundle at NVM word %u\n", len, 2 + fw_words);
    while (pos < len) {
        int n = 0;
        while (pos < len) {
            char c = (char)rd8(base + pos++);
            if (c == '\n' || c == 0)
                break;
            if (n < (int)sizeof(line) - 1)
                line[n++] = c;
        }
        line[n] = 0;
        for (int i = 0; i < n; i++)
            if (line[i] == '#') {
                n = i;
                line[n] = 0;
                break;
            }
        while (n && (line[n - 1] == ' ' || line[n - 1] == '\r'))
            line[--n] = 0;
        int ind = 0;
        while (ind < n && line[ind] == ' ')
            ind++;
        if (ind == n)
            continue;
        const char *s = line + ind;
        int sl = n - ind;
        if (ind == 2 && strneq(s, "kubernetes:", 11)) {
            kprintf("[fw] manifest: kubernetes%s\n", s + 11);
            continue;
        }
        if (ind <= 2) {
            in_units = ind == 2 && streq(s, "units:");
            continue;
        }
        if (!in_units)
            continue;
        if (ind == 4 && s[sl - 1] == ':') {
            cur = unit_by_name(s, sl - 1);
            curdev = cur ? pcie_find(KS_VENDOR, cur) : 0;
            if (!cur)
                kprintf("[fw] manifest: unknown unit '%s'\n", s);
            else if (!curdev)
                kprintf("[fw] manifest: unit %s is not on the bus, its configuration is skipped\n", s);
            continue;
        }
        if (ind == 6 && curdev && strneq(s, "cfg", 3)) {
            int k = 3;
            u32 idx = 0;
            while (k < sl && s[k] >= '0' && s[k] <= '9')
                idx = idx * 10 + (u32)(s[k++] - '0');
            if (k >= sl || s[k] != ':' || idx > 31)
                continue;
            k++;
            while (k < sl && s[k] == ' ')
                k++;
            u32 v = parse_num(s + k, sl - k);
            uwr(curdev, U_CFG(idx), v);
            writes++;
            kprintf("[fw] manifest: %s cfg%u = %u\n", unit_name(cur), idx, v);
        }
    }
    return writes;
}

/* ---- boot ---- */

static void print_boot_report(void)
{
    u32 ns = ureg(boot_unit, B_NSTEPS);
    kprintf("[fw] [rtl cycles] boot steps (cycle of entry):");
    for (u32 i = 0; i < ns && i < 32; i++) {
        uwr(boot_unit, B_STEP_SEL, i);
        u64 c = ((u64)ureg(boot_unit, B_STEP_CHI) << 32) | ureg(boot_unit, B_STEP_CLO);
        kprintf(" %s@%llu", step_name(ureg(boot_unit, B_STEP_ID)), c);
    }
    kprintf("\n[fw] [rtl cycles] LMS signature check: %u SHA-256 blocks, sig_err %u; measured digest ",
            ureg(boot_unit, B_SIG_BLOCKS), ureg(boot_unit, B_SIG_ERR));
    for (int i = 0; i < 8; i++)
        kprintf("%08x", ureg(boot_unit, B_DIGEST(i)));
    kprintf("\n[fw] [rtl cycles] sequencer total: %llu cycles\n",
            ((u64)ureg(boot_unit, U_TCYC_HI) << 32) | ureg(boot_unit, U_TCYC_LO));
}

static void halt(void)
{
    kprintf("[fw] the machine stays halted; no unit is enabled\n");
    for (;;)
        __asm__ volatile("wfi");
}

static int boot(void)
{
    u64 t0 = mtime();
    kprintf("[fw] boot controller: power-on (BIST, MEASURE with LMS signature check, REPLAY)\n");
    uwr(boot_unit, U_CMD, B_CMD_POWER_ON);
    wait_idle(boot_unit);
    u32 state = ureg(boot_unit, B_STATE);
    if (state == BS_REPLAY) {
        int blank = (int)ureg(boot_unit, B_BLANK);
        kprintf("[fw] boot controller requests the object log replay%s\n", blank ? " (blank machine)" : "");
        apply_manifest();
        u64 cyc = 0;
        u32 err = 1;
        if (!ose_unit) {
            kprintf("[fw] no object store engine on the bus: the replay cannot run\n");
        } else {
            uwr(ose_unit, U_ARG0, (u32)blank);
            uwr(ose_unit, U_CMD, O_CMD_REPLAY);
            wait_idle(ose_unit);
            u32 st = ureg(ose_unit, U_STATUS);
            cyc = ucycles(ose_unit);
            err = (st & ST_ERROR) ? 1 : 0;
            kprintf("[fw] [rtl cycles] object store replay: %llu cycles, %u OSE commands, revision %u%s\n", cyc,
                    ureg(ose_unit, U_RES1), ureg(ose_unit, U_RES0), err ? ", ERROR" : "");
        }
        uwr(boot_unit, U_ARG0, (u32)cyc);
        uwr(boot_unit, U_ARG1, (u32)(cyc >> 32));
        uwr(boot_unit, U_ARG2, err);
        uwr(boot_unit, U_CMD, B_CMD_REPLAY_DONE);
        wait_idle(boot_unit);
        state = ureg(boot_unit, B_STATE);
    }
    print_boot_report();
    print_vmtime("boot sequence", t0, mtime());
    if (state != BS_SERVING) {
        u32 e = ureg(boot_unit, B_BOOT_ERR);
        kprintf("[fw] machine halted with E%u (%s) in step %s\n", e, err_name(e),
                step_name(ureg(boot_unit, B_STEP)));
        return -1;
    }
    return 0;
}

static void enable_units(void)
{
    for (int i = 0; i < npdev; i++) {
        struct pdev *u = &pdevs[i];
        if (u->bus || u->type1 || u->vendor != KS_VENDOR || !u->barsz[0])
            continue;
        uwr(u, U_CTRL, CTRL_ENABLE);
        u32 st = ureg(u, U_STATUS);
        kprintf("[fw] unit %s: %s\n", unit_name(u->device), (st & ST_ENABLED) ? "enabled" : "did not enable");
    }
}

/* ---- interrupts ---- */

#define PLIC_PRIO(s)  (KS_PLIC + 4 * (s))
#define PLIC_EN(w)    (KS_PLIC + 0x2000 + 4 * (w))
#define PLIC_THRESH   (KS_PLIC + 0x200000)
#define PLIC_CLAIM    (KS_PLIC + 0x200004)

void trap(u32 mcause, u32 mepc)
{
    if ((mcause & 0x80000000u) && (mcause & 0xff) == 11) {
        u32 src;
        while ((src = rd32(PLIC_CLAIM)) != 0) {
            if (src >= KS_PCIE_IRQ && src < KS_PCIE_IRQ + 4)
                hotplug_service();
            wr32(PLIC_CLAIM, src);
        }
        return;
    }
    kprintf("[fw] unexpected trap mcause %08x mepc %08x\n", mcause, mepc);
    for (;;)
        __asm__ volatile("wfi");
}

static void irq_enable(void)
{
    for (int s = KS_PCIE_IRQ; s < KS_PCIE_IRQ + 4; s++)
        wr32(PLIC_PRIO(s), 1);
    wr32(PLIC_EN(KS_PCIE_IRQ / 32), 0xfu << (KS_PCIE_IRQ % 32));
    wr32(PLIC_THRESH, 0);
    __asm__ volatile("csrs mie, %0" ::"r"(1u << 11));
    __asm__ volatile("csrs mstatus, %0" ::"r"(1u << 3));
}

int main(void)
{
    u64 t0 = mtime();
    kprintf("\nsiliconetes kube-silicon boot ROM %s\n", FW_VERSION);
    kprintf("[fw] RV32 boot core, no MMU, no operating system; timing: [rtl cycles] from Verilated RTL, "
            "[vm time] is functional\n");
    pcie_enumerate();
    kprintf("[fw] PCIe: %d functions on the root complex\n", npdev);
    for (int i = 0; i < npdev; i++) {
        struct pdev *p = &pdevs[i];
        if (p->type1) {
            kprintf("[fw]   %02x:%02x.%x %04x:%04x expansion slot %d (root port)\n", p->bus, p->dev, p->fn,
                    p->vendor, p->device, p->slot);
        } else if (p->vendor == KS_VENDOR) {
            u32 caps = p->barsz[0] ? ureg(p, U_CAPS) : 0;
            kprintf("[fw]   %02x:%02x.%x %04x:%04x unit: %s, BAR0 %08x%s%s\n", p->bus, p->dev, p->fn, p->vendor,
                    p->device, unit_name(p->device), p->bar[0],
                    p->barsz[0] && ureg(p, U_MAGIC) == UNIT_MAGIC ? "" : " (no unit registers)",
                    (caps & CAP_RTL) ? ", RTL-backed" : ", functional model");
        } else {
            kprintf("[fw]   %02x:%02x.%x %04x:%04x class %06x\n", p->bus, p->dev, p->fn, p->vendor, p->device,
                    p->class_rev >> 8);
        }
    }
    boot_unit = pcie_find(KS_VENDOR, DEV_BOOT);
    ose_unit = pcie_find(KS_VENDOR, DEV_OSE);
    if (!boot_unit) {
        kprintf("[fw] no boot controller on the bus: nothing can be measured or verified\n");
        kprintf("HALT E0\n");
        halt();
    }
    if (boot() < 0)
        halt();
    enable_units();
    hotplug_arm();
    print_vmtime("power-on to units enabled", t0, mtime());
    kprintf("[fw] boot core idle; waiting for interrupts\n");
    irq_enable();
    for (;;) {
        __asm__ volatile("wfi");
    }
}
