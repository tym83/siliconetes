"""Reference model of the PostgreSQL card blocks (REL_19_0 semantics).

- satisfies_mvcc: HeapTupleSatisfiesMVCC (heapam_visibility.c:939-1096) with a
  pg_xact map and a combo-cid map, the full function including the slow path.
- fast_path: what rtl/pgcard/mvcc_vis.sv must answer (decision or firmware request).
- heap page builder and scan_filter model for rtl/pgcard/scan_filter.sv.
- crc32c: CRC-32C as computed by COMP_CRC32C/FIN_CRC32C.
"""
import struct

# t_infomask bits, src/include/access/htup_details.h:214-241
HASNULL, HASVARWIDTH = 0x0001, 0x0002
XMAX_KEYSHR_LOCK, COMBOCID, XMAX_EXCL_LOCK, XMAX_LOCK_ONLY = 0x0010, 0x0020, 0x0040, 0x0080
XMIN_COMMITTED, XMIN_INVALID = 0x0100, 0x0200
XMIN_FROZEN = XMIN_COMMITTED | XMIN_INVALID
XMAX_COMMITTED, XMAX_INVALID, XMAX_IS_MULTI, UPDATED = 0x0400, 0x0800, 0x1000, 0x2000
MOVED_OFF, MOVED_IN = 0x4000, 0x8000
LOCK_MASK = 0x0050

RES_INVISIBLE, RES_VISIBLE, RES_CLOG_XMIN, RES_CLOG_XMAX, RES_SLOW = range(5)
K_MATCH, K_CLOG, K_SLOW, K_PRED = range(4)
NXIP = 8


def is_normal(x):
    return x >= 3


def precedes(a, b):
    """TransactionIdPrecedes, transam.h:263."""
    if not is_normal(a) or not is_normal(b):
        return a < b
    d = (a - b) & 0xFFFFFFFF
    return d >= 0x80000000


def locked_only(im):
    """HEAP_XMAX_IS_LOCKED_ONLY, htup_details.h:262."""
    return bool(im & XMAX_LOCK_ONLY) or (im & (XMAX_IS_MULTI | LOCK_MASK)) == XMAX_EXCL_LOCK


class Snapshot:
    def __init__(self, xmin, xmax, xip, cur_xid, cur_cid):
        self.xmin, self.xmax, self.xip = xmin, xmax, list(xip)
        self.cur_xid, self.cur_cid = cur_xid, cur_cid

    def xid_in(self, x):
        """XidInMVCCSnapshot, snapmgr.c:1904 (no subtransactions)."""
        if precedes(x, self.xmin):
            return False
        if not precedes(x, self.xmax):
            return True
        return x in self.xip

    def is_cur(self, x):
        return is_normal(x) and x == self.cur_xid


class Tuple:
    def __init__(self, xmin, xmax, cid, infomask, cmin=None, cmax=None):
        self.xmin, self.xmax, self.cid, self.infomask = xmin, xmax, cid, infomask
        # combo cid resolution for the slow path
        self.cmin = cid if cmin is None else cmin
        self.cmax = cid if cmax is None else cmax


def satisfies_mvcc(t, s, clog, multi_update=None):
    """Full HeapTupleSatisfiesMVCC. clog: xid -> True (committed) / False (aborted).
    Returns visibility; sets hint bits on t like SetHintBitsExt."""
    im = t.infomask
    if not (im & XMIN_COMMITTED):
        if (im & XMIN_FROZEN) == XMIN_INVALID:
            return False
        if im & (MOVED_OFF | MOVED_IN):
            raise ValueError("HEAP_MOVED is not modelled")
        if s.is_cur(t.xmin):
            if t.cmin >= s.cur_cid:
                return False
            if im & XMAX_INVALID:
                return True
            if locked_only(im):
                return True
            if im & XMAX_IS_MULTI:
                x = multi_update
                if not s.is_cur(x):
                    return True
                return t.cmax >= s.cur_cid
            if not s.is_cur(t.xmax):
                t.infomask |= XMAX_INVALID
                return True
            return t.cmax >= s.cur_cid
        if s.xid_in(t.xmin):
            return False
        if clog.get(t.xmin, False):
            t.infomask |= XMIN_COMMITTED
        else:
            t.infomask |= XMIN_INVALID
            return False
    else:
        if (im & XMIN_FROZEN) != XMIN_FROZEN and s.xid_in(t.xmin):
            return False
    im = t.infomask
    if im & XMAX_INVALID:
        return True
    if locked_only(im):
        return True
    if im & XMAX_IS_MULTI:
        x = multi_update
        if s.is_cur(x):
            return t.cmax >= s.cur_cid
        if s.xid_in(x):
            return True
        return not clog.get(x, False)
    if not (im & XMAX_COMMITTED):
        if s.is_cur(t.xmax):
            return t.cmax >= s.cur_cid
        if s.xid_in(t.xmax):
            return True
        if not clog.get(t.xmax, False):
            t.infomask |= XMAX_INVALID
            return True
        t.infomask |= XMAX_COMMITTED
    else:
        if s.xid_in(t.xmax):
            return True
    return False


def fast_path(t, s, overflow=False):
    """Expected (res, xid) of mvcc_vis for the raw header fields."""
    im = t.infomask

    def sn(x):
        if precedes(x, s.xmin):
            return 0
        if not precedes(x, s.xmax):
            return 1
        if overflow:
            return 2
        return 1 if x in s.xip[:NXIP] else 0

    cid_ge = t.cid >= s.cur_cid
    if not (im & XMIN_COMMITTED):
        if (im & XMIN_FROZEN) == XMIN_INVALID:
            return RES_INVISIBLE, 0
        if im & (MOVED_OFF | MOVED_IN):
            return RES_SLOW, 0
        if s.is_cur(t.xmin):
            if im & COMBOCID:
                return RES_SLOW, 0
            if cid_ge:
                return RES_INVISIBLE, 0
            if im & XMAX_INVALID or locked_only(im):
                return RES_VISIBLE, 0
            if im & XMAX_IS_MULTI:
                return RES_SLOW, 0
            if not s.is_cur(t.xmax):
                return RES_VISIBLE, 0
            return (RES_VISIBLE if cid_ge else RES_INVISIBLE), 0
        v = sn(t.xmin)
        if v == 1:
            return RES_INVISIBLE, 0
        if v == 2:
            return RES_SLOW, 0
        return RES_CLOG_XMIN, t.xmin
    if (im & XMIN_FROZEN) != XMIN_FROZEN:
        v = sn(t.xmin)
        if v == 1:
            return RES_INVISIBLE, 0
        if v == 2:
            return RES_SLOW, 0
    if im & XMAX_INVALID or locked_only(im):
        return RES_VISIBLE, 0
    if im & XMAX_IS_MULTI:
        return RES_SLOW, 0
    v = sn(t.xmax)
    if not (im & XMAX_COMMITTED):
        if s.is_cur(t.xmax):
            if im & COMBOCID:
                return RES_SLOW, 0
            return (RES_VISIBLE if cid_ge else RES_INVISIBLE), 0
        if v == 1:
            return RES_VISIBLE, 0
        if v == 2:
            return RES_SLOW, 0
        return RES_CLOG_XMAX, t.xmax
    if v == 1:
        return RES_VISIBLE, 0
    if v == 2:
        return RES_SLOW, 0
    return RES_INVISIBLE, 0


def firmware_resolve(t, s, clog, overflow=False):
    """Fast path plus the firmware loop (pg_xact lookup, hint bits, resubmit).
    SLOW falls back to the full function. Must equal satisfies_mvcc."""
    for _ in range(4):
        res, xid = fast_path(t, s, overflow)
        if res == RES_VISIBLE:
            return True
        if res == RES_INVISIBLE:
            return False
        if res == RES_SLOW:
            return satisfies_mvcc(t, s, clog)
        committed = clog.get(xid, False)
        if res == RES_CLOG_XMIN:
            t.infomask |= XMIN_COMMITTED if committed else XMIN_INVALID
        else:
            t.infomask |= XMAX_COMMITTED if committed else XMAX_INVALID
    raise RuntimeError("firmware loop did not converge")


# ---------------------------------------------------------------- heap pages
BLCKSZ = 8192
PAGE_HDR = 24
TUPLE_HDR = 23
MAXALIGN = 8


def align(x, a):
    return (x + a - 1) & ~(a - 1)


def form_tuple(cols, values, xmin, xmax, cid, infomask, ctid=(0, 1)):
    """HeapTupleHeaderData + data in heap_fill_tuple layout.
    cols: list of 'int4' | 'int8' | 'bool' | 'text'; values: None for NULL."""
    natts = len(cols)
    hasnull = any(v is None for v in values)
    im = infomask | (HASNULL if hasnull else 0)
    hoff = TUPLE_HDR + ((natts + 7) // 8 if hasnull else 0)
    hoff = align(hoff, MAXALIGN)
    data = bytearray()
    for c, v in zip(cols, values):
        if v is None:
            continue
        if c == 'int4':
            data += b'\0' * (align(len(data), 4) - len(data)) + struct.pack('<i', v)
        elif c == 'int8':
            data += b'\0' * (align(len(data), 8) - len(data)) + struct.pack('<q', v)
        elif c == 'bool':
            data += bytes([1 if v else 0])
        elif c == 'text':
            b = v.encode()
            im |= HASVARWIDTH
            if len(b) + 1 <= 127:
                data += bytes([((len(b) + 1) << 1) | 1]) + b
            else:
                data += b'\0' * (align(len(data), 4) - len(data))
                data += struct.pack('<I', (len(b) + 4) << 2) + b
    bitmap = bytearray((natts + 7) // 8) if hasnull else bytearray()
    for i, v in enumerate(values):
        if v is not None and hasnull:
            bitmap[i // 8] |= 1 << (i % 8)
    blk, off = ctid
    hdr = struct.pack('<IIIHHHHHB', xmin, xmax, cid, blk >> 16, blk & 0xFFFF, off,
                      natts, im, hoff)
    tup = hdr + bytes(bitmap)
    tup += b'\0' * (hoff - len(tup))
    return tup + bytes(data)


def build_page(tuples, dead_slots=()):
    """tuples: list of bytes (formed tuples) or None for an LP_UNUSED slot.
    dead_slots: indices (0-based) to mark LP_DEAD."""
    page = bytearray(BLCKSZ)
    upper = BLCKSZ
    lps = []
    for i, t in enumerate(tuples):
        if t is None:
            lps.append(0)
            continue
        upper = (upper - len(t)) & ~(MAXALIGN - 1)
        page[upper:upper + len(t)] = t
        flags = 3 if i in dead_slots else 1
        lps.append(upper | (flags << 15) | (len(t) << 17))
    lower = PAGE_HDR + 4 * len(lps)
    assert lower <= upper, "page overflow"
    struct.pack_into('<QHHHHHHI', page, 0, 0, 0, 0, lower, upper, BLCKSZ, BLCKSZ | 4, 0)
    for i, lp in enumerate(lps):
        struct.pack_into('<I', page, PAGE_HDR + 4 * i, lp)
    return bytes(page)


def parse_page(page):
    lower = struct.unpack_from('<H', page, 12)[0]
    n = max(0, (lower - PAGE_HDR) // 4)
    out = []
    for i in range(n):
        lp = struct.unpack_from('<I', page, PAGE_HDR + 4 * i)[0]
        out.append((lp & 0x7FFF, (lp >> 15) & 3, lp >> 17))
    return out


def scan_model(page, s, overflow, terms, first, last):
    """Expected scan_filter outputs: list of (off, kind, res, xid).
    terms: list of (off, w8, op, val)."""
    lps = parse_page(page)
    first = max(first, 1)
    last = min(last, len(lps))
    res_list = []
    for i in range(first, last + 1):
        off, flags, ln = lps[i - 1]
        if flags != 1:
            continue
        xmin, xmax, cid = struct.unpack_from('<III', page, off)
        im, hoff = struct.unpack_from('<HB', page, off + 20)
        t = Tuple(xmin, xmax, cid, im)
        res, xid = fast_path(t, s, overflow)
        pred, short = True, False
        for (aoff, w8, op, val) in terms:
            a = off + hoff + aoff
            if w8:
                v = struct.unpack_from('<q', page, a & ~7)[0]
            else:
                v = struct.unpack_from('<i', page, a & ~3)[0]
            pred = pred and [v == val, v != val, v < val, v <= val, v > val, v >= val][op]
            if hoff + aoff + (8 if w8 else 4) > ln:
                short = True
        if res == RES_VISIBLE:
            if (im & HASNULL and terms) or short:
                res_list.append((i, K_PRED, res, 0))
            elif pred:
                res_list.append((i, K_MATCH, res, 0))
        elif res == RES_SLOW:
            res_list.append((i, K_SLOW, res, 0))
        elif res != RES_INVISIBLE:
            res_list.append((i, K_CLOG, res, xid))
    return res_list


# ---------------------------------------------------------------- CRC-32C
def _table():
    t = []
    for n in range(256):
        c = n
        for _ in range(8):
            c = (c >> 1) ^ 0x82F63B78 if c & 1 else c >> 1
        t.append(c)
    return t


_T = _table()


def crc32c(data, crc=0xFFFFFFFF, final=True):
    for b in data:
        crc = _T[(crc ^ b) & 0xFF] ^ (crc >> 8)
    return crc ^ 0xFFFFFFFF if final else crc
