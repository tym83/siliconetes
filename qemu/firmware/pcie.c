/* PCIe through the ECAM window: enumeration of the units on pcie.0, the expansion slots (root
 * ports) and the cards behind them, MSI and MSI-X setup (every function signals to the board's
 * doorbell), and the native hot-plug protocol of the slots. */
#include "ks.h"

struct pdev pdevs[MAX_PDEV];
int npdev;

static u32 unit_next = KS_PCIE_MMIO;           /* units: BARs from 0x40000000 upwards */
#define SLOT_WIN_BASE 0x60000000u               /* slot N: 64 MiB window at 0x60000000 + N * 64 MiB */
#define SLOT_WIN_SIZE 0x04000000u

/* PCIe capability registers */
#define PCIE_LNKSTA 0x12
#define PCIE_SLTCAP 0x14
#define PCIE_SLTCTL 0x18
#define PCIE_SLTSTA 0x1a
#define SLTCTL_ABPE  0x0001
#define SLTCTL_PDCE  0x0008
#define SLTCTL_HPIE  0x0020
#define SLTCTL_PIC   0x0300
#define SLTCTL_PIC_ON  0x0100
#define SLTCTL_PIC_OFF 0x0300
#define SLTCTL_PCC   0x0400
#define SLTCTL_DLLSCE 0x1000
#define SLTSTA_ABP   0x0001
#define SLTSTA_PDC   0x0008
#define SLTSTA_PDS   0x0040
#define SLTSTA_DLLSC 0x0100
#define SLTSTA_EVENTS 0x011f
#define LNKSTA_DLLLA 0x2000

static u32 ecam(int bus, int dev, int fn, int off)
{
    return KS_PCIE_ECAM | ((u32)bus << 20) | ((u32)dev << 15) | ((u32)fn << 12) | (u32)off;
}
u32 cfg_rd32(int b, int d, int f, int o) { return rd32(ecam(b, d, f, o)); }
u16 cfg_rd16(int b, int d, int f, int o) { return rd16(ecam(b, d, f, o)); }
void cfg_wr32(int b, int d, int f, int o, u32 v) { wr32(ecam(b, d, f, o), v); }
void cfg_wr16(int b, int d, int f, int o, u16 v) { wr16(ecam(b, d, f, o), v); }

const char *unit_name(u16 device)
{
    switch (device) {
    case DEV_BOOT: return "boot controller";
    case DEV_OSE: return "object store engine";
    case DEV_EVT: return "watch fabric";
    case DEV_API: return "API frontend";
    case DEV_ADMISSION: return "admission and RBAC";
    case DEV_RECONCILE: return "reconcile engine";
    case DEV_SCHED: return "scheduler";
    case DEV_SHA: return "SHA and YAML";
    }
    return "unknown unit";
}

static int find_cap(int b, int d, int f, u8 id)
{
    if (!(cfg_rd16(b, d, f, 0x06) & 0x10))
        return 0;
    int p = cfg_rd32(b, d, f, 0x34) & 0xfc;
    for (int n = 0; p && n < 48; n++) {
        u32 h = cfg_rd32(b, d, f, p);
        if ((h & 0xff) == id)
            return p;
        p = (h >> 8) & 0xfc;
    }
    return 0;
}

/* sizes and assigns the memory BARs of a type-0 function from *next, within [*next, limit) */
static int assign_bars(struct pdev *p, u32 *next, u32 limit)
{
    int b = p->bus, d = p->dev, f = p->fn;
    int nbars = p->type1 ? 2 : 6; /* a bridge header has BAR0 and BAR1 only */
    for (int i = 0; i < nbars; i++) {
        int off = 0x10 + 4 * i;
        u32 orig = cfg_rd32(b, d, f, off);
        if (orig & 1)
            continue; /* I/O BAR: the machine has no port I/O users */
        int is64 = ((orig >> 1) & 3) == 2;
        cfg_wr32(b, d, f, off, 0xffffffffu);
        u32 v = cfg_rd32(b, d, f, off) & ~0xfu;
        if (!v) {
            cfg_wr32(b, d, f, off, orig);
            if (is64)
                i++;
            continue;
        }
        u32 size = ~v + 1;
        u32 base = (*next + size - 1) & ~(size - 1);
        if (base + size > limit || base < *next) {
            kprintf("[fw] %02x:%02x.%x BAR%d of %u bytes does not fit\n", b, d, f, i, size);
            return -1;
        }
        cfg_wr32(b, d, f, off, base | (orig & 0xf));
        if (is64)
            cfg_wr32(b, d, f, off + 4, 0);
        p->bar[i] = base;
        p->barsz[i] = size;
        *next = base + size;
        if (is64)
            i++;
    }
    cfg_wr16(b, d, f, 0x04, cfg_rd16(b, d, f, 0x04) | 0x6); /* memory space, bus master */
    return 0;
}

static struct pdev *add_fn(int b, int d, int f)
{
    u32 id = cfg_rd32(b, d, f, 0);
    if ((id & 0xffff) == 0xffff || npdev >= MAX_PDEV)
        return 0;
    struct pdev *p = &pdevs[npdev++];
    for (unsigned i = 0; i < sizeof(*p); i++)
        ((u8 *)p)[i] = 0;
    p->bus = (u8)b;
    p->dev = (u8)d;
    p->fn = (u8)f;
    p->vendor = (u16)id;
    p->device = (u16)(id >> 16);
    p->class_rev = cfg_rd32(b, d, f, 0x08);
    p->type1 = (cfg_rd32(b, d, f, 0x0c) >> 16 & 0x7f) == 1;
    p->slot = -1;
    p->vec = -1;
    p->pcie_cap = (u8)find_cap(b, d, f, 0x10);
    return p;
}

/* points the function's MSI (one vector) or MSI-X (table entry 0) at the doorbell with message
 * data vec and enables it; returns 1 for MSI, 2 for MSI-X, 0 if the function has neither */
int msi_config(struct pdev *p, int vec)
{
    int b = p->bus, d = p->dev, f = p->fn;
    int cap = find_cap(b, d, f, 0x05);
    if (cap) {
        u16 ctl = cfg_rd16(b, d, f, cap + 2);
        cfg_wr32(b, d, f, cap + 4, KS_MSI + MSI_DOORBELL);
        if (ctl & 0x80) { /* 64-bit message address */
            cfg_wr32(b, d, f, cap + 8, 0);
            cfg_wr16(b, d, f, cap + 12, (u16)vec);
        } else {
            cfg_wr16(b, d, f, cap + 8, (u16)vec);
        }
        cfg_wr16(b, d, f, cap + 2, (u16)((ctl & ~0x70) | 1));
        p->vec = vec;
        return 1;
    }
    cap = find_cap(b, d, f, 0x11);
    if (cap) {
        u16 ctl = cfg_rd16(b, d, f, cap + 2);
        u32 t = cfg_rd32(b, d, f, cap + 4);
        u32 bir = t & 7;
        if (bir > 5 || !p->barsz[bir])
            return 0;
        u32 e = p->bar[bir] + (t & ~7u);
        wr32(e + 0, KS_MSI + MSI_DOORBELL);
        wr32(e + 4, 0);
        wr32(e + 8, (u32)vec);
        wr32(e + 12, 0); /* unmasked */
        cfg_wr16(b, d, f, cap + 2, (u16)((ctl | 0x8000) & ~0x4000));
        p->vec = vec;
        return 2;
    }
    return 0;
}

static const char *card_state(u32 s)
{
    static const char *n[] = {"empty", "starting", "ready", "failed", "stopped"};
    return s < 5 ? n[s] : "?";
}

static void card_info(struct pdev *c, const char *what)
{
    u32 bar0 = c->bar[0];
    char info[65];
    for (int k = 0; k < 64; k += 4) {
        u32 w = rd32(bar0 + CARD_WIN + C_INFO + k);
        for (int j = 0; j < 4; j++)
            info[k + j] = (char)(w >> (8 * j));
    }
    info[64] = 0;
    u32 st = rd32(bar0 + CARD_WIN + C_STATE);
    c->events = rd32(bar0 + CARD_WIN + C_EVENTS);
    kprintf("[fw] slot %d: %s: card %s%s%s\n", c->bus - 1, what, card_state(st), info[0] ? ": " : "", info);
}

struct pdev *slot_card(int slot)
{
    for (int i = 0; i < npdev; i++)
        if (pdevs[i].bus == slot + 1 && !pdevs[i].type1)
            return &pdevs[i];
    return 0;
}

/* a card signalled its MSI vector: it changed state (started serving, failed, stopped) */
void card_event(int slot)
{
    struct pdev *c = slot_card(slot);
    if (!c || !c->barsz[0] || c->barsz[0] <= CARD_WIN || rd32(c->bar[0] + CARD_WIN + C_MAGIC) != CARD_MAGIC)
        return;
    card_info(c, "card event");
}

static void print_card(struct pdev *c)
{
    kprintf("[fw]   %02x:%02x.%x %04x:%04x class %06x", c->bus, c->dev, c->fn, c->vendor, c->device,
            c->class_rev >> 8);
    for (int i = 0; i < 6; i++)
        if (c->barsz[i])
            kprintf(" BAR%d %08x (%u KiB)", i, c->bar[i], c->barsz[i] >> 10);
    kprintf("\n");
    if (!c->barsz[0])
        return;
    u32 bar0 = c->bar[0];
    if (c->vendor == KS_VENDOR)
        kprintf("[fw]   %s\n", c->device == 0x0101 ? "siliconetes network card" : c->device == 0x0102 ? "siliconetes GitOps card"
                              : c->device == 0x0103 ? "siliconetes PostgreSQL card" : "siliconetes card");
    if (c->vendor == 0x10de)
        kprintf("[fw]   GPU registers: ARCH_ID %08x, memory %u MiB, MIG slices %u\n", rd32(bar0 + 0x000),
                rd32(bar0 + 0x004), rd32(bar0 + 0x008));
    if (c->barsz[0] > CARD_WIN && rd32(bar0 + CARD_WIN + C_MAGIC) == CARD_MAGIC) {
        u32 n = rd32(bar0 + CARD_WIN + C_PHASES);
        kprintf("[fw]   card contract: class %u, %u hot-plug phases [rtl cycles]\n",
                rd32(bar0 + CARD_WIN + C_CLASS), n);
        for (u32 i = 0; i < n && i < 16; i++) {
            char name[49];
            for (int k = 0; k < 48; k += 4) {
                u32 w = rd32(bar0 + CARD_WIN + C_PH_NAME(i) + k);
                for (int j = 0; j < 4; j++)
                    name[k + j] = (char)(w >> (8 * j));
            }
            name[48] = 0;
            u64 cyc = ((u64)rd32(bar0 + CARD_WIN + C_PH_CHI(i)) << 32) | rd32(bar0 + CARD_WIN + C_PH_CLO(i));
            kprintf("[fw]     [rtl cycles] +%-6u cycle %-8llu %s\n", rd32(bar0 + CARD_WIN + C_PH_DELTA(i)),
                    cyc, name);
        }
    }
}

/* enumerates the card behind a powered root port */
static void card_attach(struct pdev *rp)
{
    int n = npdev;
    struct pdev *c = add_fn(rp->secbus, 0, 0);
    if (!c) {
        kprintf("[fw] slot %d: no function answers on bus %u\n", rp->slot, rp->secbus);
        return;
    }
    u32 next = rp->win_base;
    assign_bars(c, &next, rp->win_base + rp->win_size);
    kprintf("[fw] slot %d: card enumerated\n", rp->slot);
    print_card(c);
    int m = msi_config(c, VEC_CARD0 + rp->slot);
    kprintf("[fw] slot %d: card interrupts: %s vector %d\n", rp->slot, m == 1 ? "MSI" : m == 2 ? "MSI-X" : "none,",
            c->vec);
    if (c->barsz[0] > CARD_WIN && rd32(c->bar[0] + CARD_WIN + C_MAGIC) == CARD_MAGIC &&
        rd32(c->bar[0] + CARD_WIN + C_STATE))
        card_info(c, "after enumeration");
    (void)n;
}

static void card_forget(struct pdev *rp)
{
    for (int i = 0; i < npdev; i++) {
        if (pdevs[i].bus == rp->secbus && !pdevs[i].type1) {
            for (int j = i; j + 1 < npdev; j++)
                pdevs[j] = pdevs[j + 1];
            npdev--;
            i--;
        }
    }
}

static void setup_root_port(struct pdev *p, int slot)
{
    int b = p->bus, d = p->dev, f = p->fn;
    p->slot = slot;
    p->secbus = (u8)(1 + slot);
    p->win_base = SLOT_WIN_BASE + (u32)slot * SLOT_WIN_SIZE;
    p->win_size = SLOT_WIN_SIZE;
    cfg_wr32(b, d, f, 0x18, (u32)b | (u32)p->secbus << 8 | (u32)p->secbus << 16);
    cfg_wr16(b, d, f, 0x20, (u16)(p->win_base >> 16));                          /* memory base */
    cfg_wr16(b, d, f, 0x22, (u16)((p->win_base + p->win_size - 1) >> 16));     /* memory limit */
    cfg_wr16(b, d, f, 0x24, 0xfff0);                                            /* no prefetchable window */
    cfg_wr16(b, d, f, 0x26, 0x0000);
    cfg_wr16(b, d, f, 0x1c, 0x00f0);                                            /* no I/O window */
    cfg_wr16(b, d, f, 0x04, cfg_rd16(b, d, f, 0x04) | 0x6);
}

void pcie_enumerate(void)
{
    int slot = 0, unit = 0;
    npdev = 0;
    for (int d = 0; d < 32; d++) {
        struct pdev *p = add_fn(0, d, 0);
        if (!p)
            continue;
        if (p->type1) {
            assign_bars(p, &unit_next, SLOT_WIN_BASE); /* the MSI-X table of the root port */
            setup_root_port(p, slot);
            msi_config(p, VEC_SLOT0 + slot);
            slot++;
            continue;
        }
        assign_bars(p, &unit_next, SLOT_WIN_BASE);
        if (msi_config(p, VEC_UNIT0 + unit))
            unit++;
    }
    /* cards present at power-on */
    int n = npdev;
    for (int i = 0; i < n; i++) {
        struct pdev *rp = &pdevs[i];
        if (!rp->type1 || !rp->pcie_cap)
            continue;
        u16 sta = cfg_rd16(0, rp->dev, rp->fn, rp->pcie_cap + PCIE_SLTSTA);
        rp->present = (sta & SLTSTA_PDS) != 0;
    }
}

struct pdev *pcie_find(u16 vendor, u16 device)
{
    for (int i = 0; i < npdev; i++)
        if (pdevs[i].vendor == vendor && pdevs[i].device == device && pdevs[i].bus == 0)
            return &pdevs[i];
    return 0;
}

/* enables hot-plug interrupts on every slot and attaches cards present at power-on */
void hotplug_arm(void)
{
    int n = npdev;
    for (int i = 0; i < n; i++) {
        struct pdev *rp = &pdevs[i];
        if (!rp->type1 || !rp->pcie_cap)
            continue;
        int cap = rp->pcie_cap;
        u16 ctl = cfg_rd16(0, rp->dev, rp->fn, cap + PCIE_SLTCTL);
        cfg_wr16(0, rp->dev, rp->fn, cap + PCIE_SLTSTA, SLTSTA_EVENTS);
        ctl |= SLTCTL_ABPE | SLTCTL_PDCE | SLTCTL_HPIE | SLTCTL_DLLSCE;
        cfg_wr16(0, rp->dev, rp->fn, cap + PCIE_SLTCTL, ctl);
        kprintf("[fw] slot %d (%02x:%02x.%x, bus %u, window %08x): hot-plug armed, MSI-X vector %d, %s\n",
                rp->slot, rp->bus, rp->dev, rp->fn, rp->secbus, rp->win_base, rp->vec,
                rp->present ? "card present" : "empty");
        if (rp->present)
            card_attach(rp);
    }
}

/* services the native hot-plug events of all slots; the units react to cards themselves, the
 * firmware only powers slots, enumerates what appears and logs it */
void hotplug_service(void)
{
    for (int i = 0; i < npdev; i++) {
        struct pdev *rp = &pdevs[i];
        if (!rp->type1 || !rp->pcie_cap)
            continue;
        int cap = rp->pcie_cap;
        u16 sta = cfg_rd16(0, rp->dev, rp->fn, cap + PCIE_SLTSTA);
        u16 ev = sta & SLTSTA_EVENTS;
        if (!ev)
            continue;
        cfg_wr16(0, rp->dev, rp->fn, cap + PCIE_SLTSTA, ev);
        if (!(ev & (SLTSTA_PDC | SLTSTA_ABP | SLTSTA_DLLSC)))
            continue; /* command completed only */
        u64 t = mtime();
        kprintf("[fw] [vm time %llu us] slot %d: hot-plug event, slot status %04x\n",
                t / (KS_TIMEBASE / 1000000u), rp->slot, sta);
        u16 ctl = cfg_rd16(0, rp->dev, rp->fn, cap + PCIE_SLTCTL);
        int was_off = (ctl & SLTCTL_PCC) != 0;
        if (ev & SLTSTA_PDC) {
            if (sta & SLTSTA_PDS) {
                kprintf("[fw] slot %d: card inserted, powering the slot on\n", rp->slot);
                rp->present = 1;
                ctl = (u16)((ctl & ~(SLTCTL_PCC | SLTCTL_PIC)) | SLTCTL_PIC_ON);
                cfg_wr16(0, rp->dev, rp->fn, cap + PCIE_SLTCTL, ctl);
                for (int k = 0; k < 100000; k++)
                    if (cfg_rd16(0, rp->dev, rp->fn, cap + PCIE_LNKSTA) & LNKSTA_DLLLA)
                        break;
                card_attach(rp);
            } else {
                kprintf("[fw] slot %d: card removed\n", rp->slot);
                rp->present = 0;
                card_forget(rp);
            }
        }
        /* the attention button toggles the slot: pressed with the slot powered off it asks for
         * insertion (QEMU presses it together with presence detect on device_add, and the
         * insertion is handled above); pressed with the slot powered on it asks for removal
         * (device_del) */
        if ((ev & SLTSTA_ABP) && !was_off) {
            kprintf("[fw] slot %d: attention button, removal requested; powering the slot off\n", rp->slot);
            ctl |= SLTCTL_PCC | SLTCTL_PIC_OFF;
            cfg_wr16(0, rp->dev, rp->fn, cap + PCIE_SLTCTL, ctl);
        }
        if (ev & SLTSTA_DLLSC)
            kprintf("[fw] slot %d: data link %s\n", rp->slot,
                    (cfg_rd16(0, rp->dev, rp->fn, cap + PCIE_LNKSTA) & LNKSTA_DLLLA) ? "up" : "down");
    }
}
