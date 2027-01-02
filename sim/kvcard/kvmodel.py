"""Reference model of the Valkey card blocks (rtl/kvcard).

- crc16 / key_hash_slot: CRC16-XMODEM and the Redis Cluster hash slot with
  {hashtag} extraction, as keyHashSlot in Valkey 9.2.2 src/cluster.c:58-79 and
  crc16 in src/crc16.c (check value 0x31C3 for "123456789").
- crc32c_seeded: the probe hash of kv_probe (CRC-32C, reflected polynomial
  0x82F63B78, started from the card seed, no final inversion).
- KVTable: the slot table of kv_probe, command by command, with the same slot
  placement, tombstones, probe counts and result fields as the RTL.
"""

# result statuses of kv_probe
MISS, HIT, EXPIRED, INSERTED, UPDATED, NOP, FULL, NOTINT, OVERFLOW, ENTRY, END, TOOLONG = range(12)
STATUS_NAMES = ['MISS', 'HIT', 'EXPIRED', 'INSERTED', 'UPDATED', 'NOP', 'FULL', 'NOTINT', 'OVERFLOW',
                'ENTRY', 'END', 'TOOLONG']
OP_GET, OP_SET, OP_DEL, OP_INCR, OP_EXPIRE, OP_SCAN, OP_FLUSH = range(7)
F_NX, F_XX, F_KEEPTTL = 1, 2, 4
EMPTY, USED, TOMB = 0, 1, 2
M64 = (1 << 64) - 1


def crc16(data: bytes) -> int:
    c = 0
    for b in data:
        c ^= b << 8
        for _ in range(8):
            c = ((c << 1) ^ 0x1021) if c & 0x8000 else (c << 1)
            c &= 0xFFFF
    return c


def key_hash_slot(key: bytes):
    """Returns (slot, crc of the hashed bytes, hashtag used)."""
    s = key.find(b'{')
    if s >= 0:
        e = key.find(b'}', s + 1)
        if e > s + 1:
            c = crc16(key[s + 1:e])
            return c & 0x3FFF, c, 1
    c = crc16(key)
    return c & 0x3FFF, c, 0


def crc32c_seeded(seed: int, data: bytes) -> int:
    c = seed
    for b in data:
        c ^= b
        for _ in range(8):
            c = (c >> 1) ^ 0x82F63B78 if c & 1 else c >> 1
    return c


def s64(x):
    x &= M64
    return x - (1 << 64) if x >> 63 else x


class Res:
    __slots__ = ('status', 'found', 'expired', 'newkey', 'last', 'slot', 'val', 'isint', 'exp',
                 'kptr', 'klen', 'probes')

    def __init__(self, status, found=0, expired=0, newkey=0, last=0, slot=0, val=0, isint=0, exp=0,
                 kptr=0, klen=0, probes=0):
        self.status, self.found, self.expired, self.newkey, self.last = status, found, expired, newkey, last
        self.slot, self.val, self.isint, self.exp = slot, val & M64, isint, exp
        self.kptr, self.klen, self.probes = kptr, klen, probes

    def fields(self):
        return (self.status, self.found, self.expired, self.newkey, self.last, self.slot, self.val,
                self.isint, self.exp, self.kptr, self.klen, self.probes)


class Slot:
    __slots__ = ('st', 'tag', 'klen', 'kptr', 'isint', 'val', 'exp', 'key')

    def __init__(self):
        self.st, self.tag, self.klen, self.kptr, self.isint, self.val, self.exp, self.key = EMPTY, 0, 0, 0, 0, 0, 0, b''


class KVTable:
    """Functional model of kv_probe: one call per command, same results as the RTL."""

    def __init__(self, slot_aw, kbuf_aw, seed):
        self.n = 1 << slot_aw
        self.kbuf_bytes = 8 << kbuf_aw
        self.seed = seed
        self.slots = [Slot() for _ in range(self.n)]
        self.live = 0
        self.tombs = 0

    def _tomb(self, i):
        s = self.slots[i]
        s.st, s.tag, s.klen, s.kptr, s.isint, s.val, s.exp, s.key = TOMB, 0, 0, 0, 0, 0, 0, b''
        self.live -= 1
        self.tombs += 1

    def _write(self, i, tag, key, kptr, isint, val, exp):
        s = self.slots[i]
        s.st, s.tag, s.klen, s.kptr, s.isint, s.val, s.exp, s.key = USED, tag, len(key), kptr, isint, val & M64, exp, key

    def probe(self, key):
        h = crc32c_seeded(self.seed, key)
        tag = h >> 24
        idx = h & (self.n - 1)
        tomb = None
        probes = 0
        while True:
            probes += 1
            s = self.slots[idx]
            if s.st == EMPTY:
                return h, tag, False, idx, tomb, True, probes
            if s.st == USED and s.tag == tag and s.klen == len(key) and s.key == key:
                return h, tag, True, idx, tomb, False, probes
            if s.st == TOMB and tomb is None:
                tomb = idx
            if probes >= self.n:
                return h, tag, False, idx, tomb, False, probes
            idx = (idx + 1) & (self.n - 1)

    def key_cmd(self, op, flags, key, val=0, isint=0, exp=0, now=0, kptr=0):
        if len(key) > self.kbuf_bytes:
            return Res(TOOLONG)
        h, tag, hit, idx, tomb, empty, probes = self.probe(key)
        s = self.slots[idx]
        expired = hit and s.exp != 0 and s.exp <= now
        present = hit and not expired
        ins_ok = tomb is not None or empty
        ins_idx = tomb if tomb is not None else idx
        r = Res(MISS, found=int(hit), expired=int(expired), slot=idx if hit else ins_idx, probes=probes)
        if hit:
            r.val, r.isint, r.exp, r.kptr, r.klen = s.val, s.isint, s.exp, s.kptr, s.klen
        else:
            r.kptr, r.klen = kptr, len(key)

        def insert(isint_, val_, exp_):
            self._write(ins_idx, tag, key, kptr, isint_, val_, exp_)
            self.live += 1
            if tomb is not None:
                self.tombs -= 1
            r.status, r.newkey = INSERTED, 1

        if op == OP_GET:
            if present:
                r.status = HIT
            elif expired:
                self._tomb(idx)
                r.status = EXPIRED
        elif op in (OP_DEL, OP_EXPIRE):
            if present:
                r.status = HIT
                if op == OP_DEL:
                    self._tomb(idx)
                else:
                    s.exp = exp
            elif expired:
                self._tomb(idx)
                r.status = EXPIRED
        elif op == OP_SET:
            if present:
                if flags & F_NX:
                    r.status = NOP
                else:
                    s.isint, s.val = isint, val & M64
                    if not flags & F_KEEPTTL:
                        s.exp = exp
                    r.status = UPDATED
            elif expired:
                if flags & F_XX:
                    self._tomb(idx)
                    r.status = NOP
                else:
                    s.isint, s.val, s.exp = isint, val & M64, exp
                    r.status = INSERTED
            elif flags & F_XX:
                r.status = NOP
            elif not ins_ok:
                r.status = FULL
            else:
                insert(isint, val, exp)
        elif op == OP_INCR:
            if present:
                if not s.isint:
                    r.status = NOTINT
                else:
                    a, b = s64(s.val), s64(val)
                    t = a + b
                    if t >= 1 << 63 or t < -(1 << 63):
                        r.status = OVERFLOW
                    else:
                        s.val = t & M64
                        r.status, r.val = UPDATED, t & M64
            elif expired:
                s.isint, s.val, s.exp = 1, val & M64, 0
                r.status = INSERTED
            elif not ins_ok:
                r.status = FULL
            else:
                insert(1, val, 0)
        return r

    def scan(self, cursor, count, now):
        out = []
        idx, n = cursor, 0
        while True:
            s = self.slots[idx]
            if s.st == USED:
                exp = s.exp != 0 and s.exp <= now
                out.append(Res(EXPIRED if exp else ENTRY, found=1, expired=int(exp), slot=idx, val=s.val,
                               isint=s.isint, exp=s.exp, kptr=s.kptr, klen=s.klen))
                if exp:
                    self._tomb(idx)
            if idx == self.n - 1 or n + 1 >= count:
                out.append(Res(END, last=1, slot=(idx + 1) & (self.n - 1)))
                return out
            idx += 1
            n += 1

    def flush(self):
        self.slots = [Slot() for _ in range(self.n)]
        self.live = self.tombs = 0
        return [Res(END, last=1)]
