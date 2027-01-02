#!/usr/bin/env python3
"""Vectors for lms_verify: an LMS_SHA256_M32_H10 / LMOTS_SHA256_N32_W4 key from a fixed seed,
valid signatures at several leaves and tampered or malformed signatures."""
import hashlib
import os
import struct
import sys

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import lms_ref as L

SEED = hashlib.sha256(b"siliconetes root of trust test seed").digest()
I = hashlib.sha256(b"siliconetes I").digest()[:16]
T = L.keygen(I, SEED, 10, 4)
root = T[1]
pub = struct.pack(">II", 6, 3) + I + root

def msg(n):
    return hashlib.sha256(b"firmware||bundle #%d" % n).digest()

def flip(sig, byte, bit=0):
    b = bytearray(sig)
    b[byte] ^= 1 << bit
    return bytes(b)

cases = []
for q in (0, 1, 513, 1023):
    m = msg(q)
    s = L.sign(I, SEED, T, q, m, 10, 4)
    assert len(s) == 627 * 4 and L.verify(pub, m, s)
    cases.append((f"valid q={q}", m, s, 1, 0))
s7 = L.sign(I, SEED, T, 7, msg(7), 10, 4)
cases.append(("other message", msg(8), s7, 0, 4))
cases.append(("y[5] bit flipped", msg(7), flip(s7, 40 + 32 * 5 + 3), 0, 4))
cases.append(("C bit flipped", msg(7), flip(s7, 8, 7), 0, 4))
cases.append(("path[9] bit flipped", msg(7), flip(s7, 4 * 547 + 32 * 9 + 31), 0, 4))
cases.append(("q changed to 8", msg(7), struct.pack(">I", 8) + s7[4:], 0, 4))
cases.append(("LMOTS type 4", msg(7), s7[:4] + struct.pack(">I", 4) + s7[8:], 0, 1))
cases.append(("LMS type 5", msg(7), s7[:4 * 546] + struct.pack(">I", 5) + s7[4 * 547:], 0, 2))
cases.append(("q out of range", msg(7), struct.pack(">I", 1024) + s7[4:], 0, 3))

os.makedirs("sig", exist_ok=True)
with open("vectors.txt", "w") as f:
    for n, (name, m, s, v, e) in enumerate(cases):
        assert L.verify(pub, m, s) == bool(v), name
        with open(f"sig/sig{n}.hex", "w") as g:
            for w in range(627):
                g.write(s[4 * w:4 * w + 4].hex() + "\n")
        f.write(f"{I.hex()} {root.hex()} {m.hex()} {v} {e}\n")
        print(f"{n}: {name}: expect valid={v} err={e}")
