#!/usr/bin/env python3
"""Vectors for crc16_slot: keys split into 0..8-byte beats.

Each line is one beat: first last nbytes data(64 bit, byte 0 in the low byte) slot crc tag
(slot, crc and tag are checked on the last beat only).

Fixed keys come from the Valkey documentation and source:
- "123456789": CRC16-XMODEM check value 0x31C3 (src/crc16.c:44, tag 9.2.2;
  topics/cluster-spec.md in valkey-io/valkey-doc).
- CLUSTER KEYSLOT examples: somekey -> 11058, foo{hash_tag} -> 2515,
  bar{hash_tag} -> 2515 (commands/cluster-keyslot.md in valkey-io/valkey-doc).
- hash tag rules from topics/cluster-spec.md: {user1000}.following and
  {user1000}.followers share a slot; foo{}{bar} hashes the whole key;
  foo{{bar}}zap hashes "{bar"; foo{bar}{zap} hashes "bar".
Random keys follow, many of them with braces in random places.
"""
import os, random, sys
sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), '..'))
from kvmodel import crc16, key_hash_slot  # noqa

rng = random.Random(16)
assert crc16(b'123456789') == 0x31C3
assert key_hash_slot(b'somekey')[0] == 11058
assert key_hash_slot(b'foo{hash_tag}')[0] == 2515 == key_hash_slot(b'bar{hash_tag}')[0]
assert key_hash_slot(b'{user1000}.following')[0] == key_hash_slot(b'{user1000}.followers')[0] == crc16(b'user1000') & 0x3FFF
assert key_hash_slot(b'foo{}{bar}') == (crc16(b'foo{}{bar}') & 0x3FFF, crc16(b'foo{}{bar}'), 0)
assert key_hash_slot(b'foo{{bar}}zap')[1] == crc16(b'{bar')
assert key_hash_slot(b'foo{bar}{zap}')[1] == crc16(b'bar')

fixed = [b'123456789', b'somekey', b'foo{hash_tag}', b'bar{hash_tag}', b'{user1000}.following',
         b'{user1000}.followers', b'foo{}{bar}', b'foo{{bar}}zap', b'foo{bar}{zap}', b'', b'{', b'}', b'{}',
         b'{a}', b'a{b', b'}{a}', b'{' * 20 + b'}', b'x' * 300 + b'{tag}']
keys = list(fixed)
alpha = b'ab{}:.-_0123456789'
for i in range(400):
    n = rng.choice([rng.randint(0, 12), rng.randint(0, 40), rng.randint(0, 200)])
    if rng.random() < 0.5:
        keys.append(bytes(rng.choice(alpha) for _ in range(n)))
    else:
        keys.append(bytes(rng.getrandbits(8) for _ in range(n)))

lines = []
for k in keys:
    slot, crc, tag = key_hash_slot(k)
    pos, first = 0, 1
    while True:
        n = min(len(k) - pos, rng.choice([8, 8, 8, rng.randint(0, 8)]))
        chunk = k[pos:pos + n]
        pos += n
        last = int(pos == len(k) and (n > 0 or len(k) == 0 or rng.random() < 0.5))
        lines.append('%x %x %x %016x %04x %04x %x' % (first, last, n, int.from_bytes(chunk + b'\0' * (8 - n), 'little'),
                                                      slot if last else 0, crc if last else 0, tag if last else 0))
        first = 0
        if last:
            break
open(os.path.join(os.path.dirname(os.path.abspath(__file__)), 'vectors.txt'), 'w').write('\n'.join(lines) + '\n')
print('keys=%d beats=%d crc16("123456789")=%04x slot(somekey)=%d slot(foo{hash_tag})=%d' %
      (len(keys), len(lines), crc16(b'123456789'), key_hash_slot(b'somekey')[0], key_hash_slot(b'foo{hash_tag}')[0]))
