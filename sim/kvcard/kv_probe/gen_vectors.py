#!/usr/bin/env python3
"""Vectors for kv_probe (testbench parameters SLOT_AW=6, KEY_AW=10, KBUF_AW=4).

A small table (64 slots, keys up to 128 bytes) makes collisions, probe chains,
tombstones, a full table and keys that are too long all frequent. The script
plays the card firmware: it allocates key heap space first-fit, frees it when a
result says the key left the table or the allocation was not used, and checks
every command with the reference model (kvmodel.KVTable).

Lines (hex fields):
  0 op flags val isint exp now kptr cursor count nbeats     command
  1 nbytes data last                                        key beat
  2 status found expired newkey last slot val isint exp kptr klen probes   expected result
"""
import os, random, sys
sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), '..'))
from kvmodel import *  # noqa

SLOT_AW, KEY_AW, KBUF_AW, SEED = 6, 10, 4, 0x5EED1234
rng = random.Random(64)
T = KVTable(SLOT_AW, KBUF_AW, SEED)
HEAP = 1 << KEY_AW
free = [(0, HEAP)]
lines = []
stats = {}
now = 1000


def alloc(nw):
    if nw == 0:
        return 0
    for i, (a, n) in enumerate(free):
        if n >= nw:
            free[i] = (a + nw, n - nw)
            return a
    return None


def release(a, nw):
    if nw == 0:
        return
    free.append((a, nw))
    free.sort()
    m = []
    for a2, n2 in free:
        if m and m[-1][0] + m[-1][1] == a2:
            m[-1] = (m[-1][0], m[-1][1] + n2)
        elif n2:
            m.append((a2, n2))
    free[:] = m


def nwords(n):
    return (n + 7) // 8


def emit_res(rs):
    for r in rs:
        lines.append('2 ' + ' '.join('%x' % f for f in r.fields()))
        stats[STATUS_NAMES[r.status]] = stats.get(STATUS_NAMES[r.status], 0) + 1


def beats(key):
    out, pos = [], 0
    while True:
        n = min(len(key) - pos, 8)            # every beat but the last carries 8 bytes
        chunk = key[pos:pos + n]
        pos += n
        last = int(pos == len(key))
        out.append('1 %x %016x %x' % (n, int.from_bytes(chunk + b'\0' * (8 - n), 'little'), last))
        if last:
            return out


def key_cmd(op, key, flags=0, val=0, isint=0, exp=0):
    nw = nwords(len(key)) if len(key) <= T.kbuf_bytes else 0
    kptr = alloc(nw)
    if kptr is None:
        return None
    bl = beats(key)
    lines.append('0 %x %x %x %x %x %x %x 0 0 %x' % (op, flags, val & M64, isint, exp, now, kptr, len(bl)))
    lines.extend(bl)
    r = T.key_cmd(op, flags, key, val, isint, exp, now, kptr)
    emit_res([r])
    if not r.newkey:
        release(kptr, nw)
    gone = r.status == EXPIRED or (op == OP_DEL and r.status == HIT) or (op == OP_SET and r.status == NOP and r.expired)
    if gone:
        release(r.kptr, nwords(r.klen))
    return r


def scan_all(count):
    global now
    cur = 0
    while True:
        lines.append('0 %x 0 0 0 0 %x 0 %x %x 0' % (OP_SCAN, now, cur, count))
        rs = T.scan(cur, count, now)
        emit_res(rs)
        for r in rs:
            if r.status == EXPIRED:
                release(r.kptr, nwords(r.klen))
        cur = rs[-1].slot
        if cur == 0:
            return


def flush():
    lines.append('0 %x 0 0 0 0 %x 0 0 0 0' % (OP_FLUSH, now))
    emit_res(T.flush())
    free[:] = [(0, HEAP)]


def rkey():
    n = rng.choice([0, 1, 3, 7, 8, 9, 15, 16, 17, 24, 31, 40, 63, 64, 100, 128, 129, 140])
    if rng.random() < 0.7:
        n = rng.randint(1, 24)
    return bytes(rng.getrandbits(8) for _ in range(n))


universe = [rkey() for _ in range(70)] + [b'', b'k', b'user:1000', b'{user1000}.following', b'x' * 128, b'y' * 129]

# phase 1: random mixed commands
for i in range(2500):
    k = rng.choice(universe)
    c = rng.random()
    if rng.random() < 0.05:
        now += rng.randint(1, 400)
    if c < 0.30:
        key_cmd(OP_GET, k)
    elif c < 0.55:
        fl = rng.choice([0, 0, 0, F_NX, F_XX, F_KEEPTTL, F_XX | F_KEEPTTL])
        isint = rng.random() < 0.3
        val = rng.randint(-1000, 1000) if isint else rng.getrandbits(32)
        exp = 0 if rng.random() < 0.6 or fl & F_KEEPTTL else now + rng.randint(1, 800)
        key_cmd(OP_SET, k, fl, val, int(isint), exp)
    elif c < 0.70:
        key_cmd(OP_DEL, k)
    elif c < 0.85:
        d = rng.choice([1, -1, rng.randint(-100, 100), (1 << 63) - 1, -(1 << 63)])
        key_cmd(OP_INCR, k, 0, d, 0)
    elif c < 0.97:
        key_cmd(OP_EXPIRE, k, 0, 0, 0, rng.choice([0, now + rng.randint(1, 800)]))
    else:
        scan_all(rng.choice([1, 5, 16, 64]))

# phase 2: overflow and non-integer values
flush()
key_cmd(OP_SET, b'max', 0, (1 << 63) - 1, 1)
key_cmd(OP_INCR, b'max', 0, 1)
key_cmd(OP_INCR, b'max', 0, -1)
key_cmd(OP_SET, b'min', 0, -(1 << 63), 1)
key_cmd(OP_INCR, b'min', 0, -1)
key_cmd(OP_SET, b'str', 0, 7, 0)
key_cmd(OP_INCR, b'str', 0, 1)
key_cmd(OP_INCR, b'fresh', 0, 5)
key_cmd(OP_GET, b'fresh')

# phase 3: fill the table to FULL, then reuse tombstones
flush()
filled = []
for i in range(80):
    k = b'fill:%d' % i
    r = key_cmd(OP_SET, k, 0, i, 1)
    if r is not None and r.status == INSERTED:
        filled.append(k)
key_cmd(OP_GET, b'absent-key')
for k in filled[::3]:
    key_cmd(OP_DEL, k)
for i in range(30):
    key_cmd(OP_SET, b'again:%d' % i, 0, i, 1)
    key_cmd(OP_GET, b'absent:%d' % i)
scan_all(7)

# phase 4: expiry everywhere, then active expiry by SCAN
flush()
for i in range(40):
    key_cmd(OP_SET, b'ttl:%d' % i, 0, i, 1, now + 10 + i)
now += 30
for i in range(0, 40, 4):
    key_cmd(OP_GET, b'ttl:%d' % i)
scan_all(9)
for i in range(40):
    key_cmd(OP_SET, b'ttl:%d' % i, F_XX, i, 1)
flush()
key_cmd(OP_GET, b'ttl:1')

open(os.path.join(os.path.dirname(os.path.abspath(__file__)), 'vectors.txt'), 'w').write('\n'.join(lines) + '\n')
ncmd = sum(1 for l in lines if l.startswith('0 '))
print('commands=%d results=%d live_at_end=%d statuses=%s' % (ncmd, sum(stats.values()), T.live,
      ' '.join('%s:%d' % kv for kv in sorted(stats.items()))))
