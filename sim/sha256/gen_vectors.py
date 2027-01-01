#!/usr/bin/env python3
"""Generate sim/sha256/vectors.txt: one padded block per line.

Line format: <first> <block, 128 hex digits> <expected digest after this block, 64 hex>.
Intermediate digests come from the reference compression below; the final
digest of every message is cross-checked with hashlib before writing.
"""
import hashlib, os, struct

IV = [0x6a09e667, 0xbb67ae85, 0x3c6ef372, 0xa54ff53a, 0x510e527f, 0x9b05688c, 0x1f83d9ab, 0x5be0cd19]

def _primes(n):
    p, x = [], 2
    while len(p) < n:
        if all(x % q for q in p):
            p.append(x)
        x += 1
    return p

def _frac_cuberoot(p):
    lo, hi = 0, 1 << 40                     # integer cube root of p << 96
    while lo < hi:
        mid = (lo + hi + 1) // 2
        if mid ** 3 <= p << 96: lo = mid
        else: hi = mid - 1
    return lo & 0xFFFFFFFF

K = [_frac_cuberoot(p) for p in _primes(64)]
M = 0xFFFFFFFF

def rotr(x, n):
    return ((x >> n) | (x << (32 - n))) & M

def compress(h, block):
    w = list(struct.unpack(">16I", block))
    for t in range(16, 64):
        s0 = rotr(w[t-15], 7) ^ rotr(w[t-15], 18) ^ (w[t-15] >> 3)
        s1 = rotr(w[t-2], 17) ^ rotr(w[t-2], 19) ^ (w[t-2] >> 10)
        w.append((w[t-16] + s0 + w[t-7] + s1) & M)
    a, b, c, d, e, f, g, hh = h
    for t in range(64):
        t1 = (hh + (rotr(e, 6) ^ rotr(e, 11) ^ rotr(e, 25)) + ((e & f) ^ (~e & g)) + K[t] + w[t]) & M
        t2 = ((rotr(a, 2) ^ rotr(a, 13) ^ rotr(a, 22)) + ((a & b) ^ (a & c) ^ (b & c))) & M
        a, b, c, d, e, f, g, hh = (t1 + t2) & M, a, b, c, (d + t1) & M, e, f, g
    return [(x + y) & M for x, y in zip(h, (a, b, c, d, e, f, g, hh))]

def pad(msg):
    l = len(msg) * 8
    msg += b"\x80" + b"\x00" * ((55 - len(msg)) % 64) + struct.pack(">Q", l)
    return [msg[i:i+64] for i in range(0, len(msg), 64)]

MESSAGES = [
    ("NIST abc", b"abc"),
    ("NIST empty", b""),
    ("NIST 448-bit", b"abcdbcdecdefdefgefghfghighijhijkijkljklmklmnlmnomnopnopq"),
    ("NIST 896-bit", b"abcdefghbcdefghicdefghijdefghijkefghijklfghijklmghijklmnhijklmnoijklmnopjklmnopqklmnopqrlmnopqrsmnopqrstnopqrstu"),
    ("1000 x a", b"a" * 1000),
]

def main():
    out = []
    for name, msg in MESSAGES:
        h = IV
        for i, blk in enumerate(pad(msg)):
            h = compress(h, blk)
            out.append("%d %s %s" % (1 if i == 0 else 0, blk.hex(), "".join("%08x" % x for x in h)))
        final = "".join("%08x" % x for x in h)
        assert final == hashlib.sha256(msg).hexdigest(), name
        print("%-14s blocks=%d sha256=%s" % (name, len(pad(msg)), final))
    with open(os.path.join(os.path.dirname(os.path.abspath(__file__)), "vectors.txt"), "w") as f:
        f.write("\n".join(out) + "\n")

if __name__ == "__main__":
    main()
