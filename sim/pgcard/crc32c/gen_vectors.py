#!/usr/bin/env python3
"""Vectors for crc32c: messages split into 1..8-byte beats.

Each line is one beat: first last nbytes data(64 bit, byte 0 in the low byte) expected_crc
(expected_crc is checked on the last beat only). Messages: the CRC-32C check string
"123456789" (0xE3069283), the empty-tail and all-zero cases, and PostgreSQL-style WAL
records: record data followed by the first 20 bytes of the 24-byte XLogRecord header,
which is the order XLogRecordAssemble feeds COMP_CRC32C.
"""
import os, random, struct, sys
sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), '..'))
from pgmodel import crc32c  # noqa

rng = random.Random(32)
assert crc32c(b'123456789') == 0xE3069283


def wal_record(xid, rmid, info, data):
    tot = 24 + len(data)
    hdr = struct.pack('<IIQBBH', tot, xid, rng.getrandbits(40), info, rmid, 0)   # 20 bytes
    return data + hdr


msgs = [b'123456789', b'\0' * 32, b'\xff' * 32, b'a', bytes(range(256))]
for i in range(60):
    msgs.append(wal_record(1000 + i, 10, 0x00, bytes(rng.getrandbits(8) for _ in range(rng.randint(1, 300)))))
for i in range(40):
    msgs.append(bytes(rng.getrandbits(8) for _ in range(rng.randint(1, 2000))))

lines, nbytes = [], 0
for m in msgs:
    exp = crc32c(m)
    pos, first = 0, 1
    while pos < len(m):
        n = min(len(m) - pos, rng.choice([8, 8, 8, rng.randint(1, 8)]))
        chunk = m[pos:pos + n]
        pos += n
        last = int(pos == len(m))
        lines.append('%x %x %x %016x %08x' % (first, last, n, int.from_bytes(chunk + b'\0' * (8 - n), 'little'),
                                             exp if last else 0))
        first = 0
    nbytes += len(m)
open(os.path.join(os.path.dirname(os.path.abspath(__file__)), 'vectors.txt'), 'w').write('\n'.join(lines) + '\n')
print('messages=%d bytes=%d beats=%d check("123456789")=%08x' % (len(msgs), nbytes, len(lines), crc32c(b'123456789')))
