#!/usr/bin/env python3
"""Generate sim/sha1/vectors.txt: one padded block per line.

Line format: <first> <block, 128 hex digits> <expected digest after this block, 40 hex>.
Intermediate digests come from the reference compression below; the final
digest of every message is cross-checked with hashlib before writing.
"""
import hashlib, os, struct

IV = [0x67452301, 0xEFCDAB89, 0x98BADCFE, 0x10325476, 0xC3D2E1F0]

def rotl(x, n):
    return ((x << n) | (x >> (32 - n))) & 0xFFFFFFFF

def compress(h, block):
    w = list(struct.unpack(">16I", block))
    for t in range(16, 80):
        w.append(rotl(w[t-3] ^ w[t-8] ^ w[t-14] ^ w[t-16], 1))
    a, b, c, d, e = h
    for t in range(80):
        if t < 20:   f, k = (b & c) | (~b & d), 0x5A827999
        elif t < 40: f, k = b ^ c ^ d, 0x6ED9EBA1
        elif t < 60: f, k = (b & c) | (b & d) | (c & d), 0x8F1BBCDC
        else:        f, k = b ^ c ^ d, 0xCA62C1D6
        a, b, c, d, e = (rotl(a, 5) + f + e + k + w[t]) & 0xFFFFFFFF, a, rotl(b, 30), c, d
    return [(x + y) & 0xFFFFFFFF for x, y in zip(h, (a, b, c, d, e))]

def pad(msg):
    l = len(msg) * 8
    msg += b"\x80" + b"\x00" * ((55 - len(msg)) % 64) + struct.pack(">Q", l)
    return [msg[i:i+64] for i in range(0, len(msg), 64)]

MESSAGES = [
    ("NIST abc", b"abc"),
    ("NIST empty", b""),
    ("NIST 448-bit", b"abcdbcdecdefdefgefghfghighijhijkijkljklmklmnlmnomnopnopq"),
    ("git blob hello", b"blob 6\x00hello\n"),   # git hash-object of "hello\n"
    ("git blob 1000 x", b"blob 1000\x00" + b"x" * 1000),
]

def main():
    out = []
    for name, msg in MESSAGES:
        h = IV
        for i, blk in enumerate(pad(msg)):
            h = compress(h, blk)
            out.append("%d %s %s" % (1 if i == 0 else 0, blk.hex(), "".join("%08x" % x for x in h)))
        final = "".join("%08x" % x for x in h)
        assert final == hashlib.sha1(msg).hexdigest(), name
        print("%-16s blocks=%d sha1=%s" % (name, len(pad(msg)), final))
    with open(os.path.join(os.path.dirname(os.path.abspath(__file__)), "vectors.txt"), "w") as f:
        f.write("\n".join(out) + "\n")

if __name__ == "__main__":
    main()
