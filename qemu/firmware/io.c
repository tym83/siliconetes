/* Console UART (16550), a small printf and the 10 MHz clock source of the board. */
#include <stdarg.h>
#include "ks.h"

#define LSR 5
#define LSR_THRE 0x20

void putc_(char c)
{
    if (c == '\n')
        putc_('\r');
    while (!(rd8(KS_UART0 + LSR) & LSR_THRE))
        ;
    wr8(KS_UART0, (u8)c);
}

void puts_(const char *s)
{
    while (*s)
        putc_(*s++);
}

static void putu64(u64 v, int base, int width, char pad, int left)
{
    char buf[24];
    int n = 0;
    do {
        int d = (int)(v % (u64)base);
        buf[n++] = (char)(d < 10 ? '0' + d : 'a' + d - 10);
        v /= (u64)base;
    } while (v && n < 24);
    int len = n;
    while (!left && n < width && n < 24)
        buf[n++] = pad;
    while (n)
        putc_(buf[--n]);
    while (left && len++ < width)
        putc_(' ');
}

/* %s %c %d %u %x %llu %llx with an optional width, zero-padded (%08x) or left-justified (%-6u) */
void kprintf(const char *fmt, ...)
{
    va_list ap;
    va_start(ap, fmt);
    for (; *fmt; fmt++) {
        if (*fmt != '%') {
            putc_(*fmt);
            continue;
        }
        fmt++;
        char pad = ' ';
        int width = 0, ll = 0, left = 0;
        if (*fmt == '-') {
            left = 1;
            fmt++;
        }
        if (*fmt == '0') {
            pad = '0';
            fmt++;
        }
        while (*fmt >= '0' && *fmt <= '9')
            width = width * 10 + (*fmt++ - '0');
        while (*fmt == 'l') {
            ll++;
            fmt++;
        }
        switch (*fmt) {
        case 's': puts_(va_arg(ap, const char *)); break;
        case 'c': putc_((char)va_arg(ap, int)); break;
        case 'd': {
            long long v = ll >= 2 ? va_arg(ap, long long) : va_arg(ap, int);
            if (v < 0) {
                putc_('-');
                v = -v;
            }
            putu64((u64)v, 10, width, pad, left);
            break;
        }
        case 'u': putu64(ll >= 2 ? va_arg(ap, u64) : va_arg(ap, u32), 10, width, pad, left); break;
        case 'x': putu64(ll >= 2 ? va_arg(ap, u64) : va_arg(ap, u32), 16, width, pad, left); break;
        case '%': putc_('%'); break;
        default: putc_('?'); break;
        }
    }
    va_end(ap);
}

u64 mtime(void)
{
    u32 hi, lo;
    do {
        hi = rd32(KS_MTIME + 4);
        lo = rd32(KS_MTIME);
    } while (hi != rd32(KS_MTIME + 4));
    return ((u64)hi << 32) | lo;
}

/* VM time is functional: it shows the order of events, not how long the chip takes. */
void print_vmtime(const char *what, u64 t0, u64 t1)
{
    u64 us = (t1 - t0) / (KS_TIMEBASE / 1000000u);
    kprintf("[fw] [vm time, functional] %s: %llu.%03llu ms\n", what, us / 1000, us % 1000);
}

int streq(const char *a, const char *b)
{
    while (*a && *a == *b) {
        a++;
        b++;
    }
    return *a == *b;
}

int strneq(const char *a, const char *b, int n)
{
    for (int i = 0; i < n; i++) {
        if (a[i] != b[i])
            return 0;
        if (!a[i])
            return 1;
    }
    return 1;
}

/* the compiler emits calls to these for structure copies */
void *memcpy(void *d, const void *s, unsigned n)
{
    u8 *dp = d;
    const u8 *sp = s;
    while (n--)
        *dp++ = *sp++;
    return d;
}

void *memset(void *d, int c, unsigned n)
{
    u8 *dp = d;
    while (n--)
        *dp++ = (u8)c;
    return d;
}
