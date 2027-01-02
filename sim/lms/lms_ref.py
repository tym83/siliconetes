#!/usr/bin/env python3
"""Reference model of LMS hash-based signatures (RFC 8554): key generation (Appendix A),
signing and verification, for LMS_SHA256_M32_H{5,10} with LMOTS_SHA256_N32_W{4,8}.
Used to check the RFC test vectors and to produce vectors for the lms_verify RTL."""
import hashlib
import re
import struct
import sys

D_PBLC, D_MESG, D_LEAF, D_INTR = b"\x80\x80", b"\x81\x81", b"\x82\x82", b"\x83\x83"
LMS = {5: (0x05, 5), 6: (0x06, 10)}            # typecode -> (typecode, h)
OTS = {4: (0x04, 8, 34, 0), 3: (0x03, 4, 67, 4)}  # typecode -> (typecode, w, p, ls)
LMS_BY_H = {5: 5, 10: 6}
OTS_BY_W = {8: 4, 4: 3}


def H(*parts):
    return hashlib.sha256(b"".join(parts)).digest()


def u32(x):
    return struct.pack(">I", x)


def u16(x):
    return struct.pack(">H", x)


def coef(s, i, w):
    return (s[(i * w) // 8] >> (8 - (w * (i % (8 // w)) + w))) & ((1 << w) - 1)


def cksm(s, w, ls):
    total = sum((1 << w) - 1 - coef(s, i, w) for i in range(32 * 8 // w))
    return u16((total << ls) & 0xFFFF)


def ots_pub(I, q, seed, w, p):
    """Appendix A private key element x[i] = H(I || q || i || 0xff || SEED) and its public key."""
    ys = []
    for i in range(p):
        tmp = H(I, u32(q), u16(i), b"\xff", seed)
        for j in range((1 << w) - 1):
            tmp = H(I, u32(q), u16(i), bytes([j]), tmp)
        ys.append(tmp)
    return H(I, u32(q), D_PBLC, *ys)


def keygen(I, seed, h, w):
    p = OTS[OTS_BY_W[w]][2]
    n_leaves = 1 << h
    T = {}
    for r in range(2 * n_leaves - 1, 0, -1):
        if r >= n_leaves:
            T[r] = H(I, u32(r), D_LEAF, ots_pub(I, r - n_leaves, seed, w, p))
        else:
            T[r] = H(I, u32(r), D_INTR, T[2 * r], T[2 * r + 1])
    return T


def sign(I, seed, T, q, msg, h, w, C=None):
    _, _, p, ls = OTS[OTS_BY_W[w]]
    C = C or H(b"C", I, u32(q), seed)
    Q = H(I, u32(q), D_MESG, C, msg)
    Qc = Q + cksm(Q, w, ls)
    ys = []
    for i in range(p):
        tmp = H(I, u32(q), u16(i), b"\xff", seed)
        for j in range(coef(Qc, i, w)):
            tmp = H(I, u32(q), u16(i), bytes([j]), tmp)
        ys.append(tmp)
    ots = u32(OTS_BY_W[w]) + C + b"".join(ys)
    r = (1 << h) + q
    path = []
    for _ in range(h):
        path.append(T[r ^ 1])
        r //= 2
    return u32(q) + ots + u32(LMS_BY_H[h]) + b"".join(path)


def verify(pub, msg, sig, trace=None):
    """pub = u32(lms type) || u32(ots type) || I || T[1]; returns True or False."""
    lms_t, ots_t = struct.unpack(">II", pub[:8])
    I, root = pub[8:24], pub[24:56]
    _, h = LMS[lms_t]
    _, w, p, ls = OTS[ots_t]
    q = struct.unpack(">I", sig[:4])[0]
    if struct.unpack(">I", sig[4:8])[0] != ots_t:
        return False
    C = sig[8:40]
    ys = [sig[40 + 32 * i: 72 + 32 * i] for i in range(p)]
    o = 40 + 32 * p
    if struct.unpack(">I", sig[o:o + 4])[0] != lms_t:
        return False
    path = [sig[o + 4 + 32 * i: o + 36 + 32 * i] for i in range(h)]
    if q >= (1 << h):
        return False
    Q = H(I, u32(q), D_MESG, C, msg)
    Qc = Q + cksm(Q, w, ls)
    zs, nhash = [], 1
    for i in range(p):
        tmp = ys[i]
        for j in range(coef(Qc, i, w), (1 << w) - 1):
            tmp = H(I, u32(q), u16(i), bytes([j]), tmp)
            nhash += 1
        zs.append(tmp)
    Kc = H(I, u32(q), D_PBLC, *zs)
    r = (1 << h) + q
    tmp = H(I, u32(r), D_LEAF, Kc)
    nhash += 2
    for i in range(h):
        if r & 1:
            tmp = H(I, u32(r // 2), D_INTR, path[i], tmp)
        else:
            tmp = H(I, u32(r // 2), D_INTR, tmp, path[i])
        r //= 2
        nhash += 1
    if trace is not None:
        trace.update(q=q, Q=Q, Kc=Kc, root=tmp, hashes=nhash)
    return tmp == root


def rfc_hex(text, start, end):
    seg = text[text.index(start): text.index(end, text.index(start) + 1) if end else len(text)]
    out = bytearray()
    for line in seg.split("\n"):
        if line.startswith("RFC 8554") or line.startswith("McGrew"):
            continue  # page header and footer
        line = line.split("#")[0].split("|")[0].rstrip()
        m = re.search(r"(?:^|\s)([0-9a-f]{2,})$", line)
        if m and len(m.group(1)) % 2 == 0:
            out += bytes.fromhex(m.group(1))
    return bytes(out)


def hss_verify(pub, msg, sig):
    """Two-level HSS as in the RFC test cases: sig = Nspk || sig[0] || pub[1] || sig[1]."""
    levels = struct.unpack(">I", pub[:4])[0]
    nspk = struct.unpack(">I", sig[:4])[0]
    assert nspk == levels - 1 == 1
    top = pub[4:]
    rest = sig[4:]
    # length of the top signature: q(4) + ots(4 + 32 + 32p) + type(4) + 32h
    _, w, p, _ = OTS[struct.unpack(">I", top[4:8])[0]]
    _, h = LMS[struct.unpack(">I", top[:4])[0]]
    n0 = 4 + 4 + 32 + 32 * p + 4 + 32 * h
    s0, pub1, s1 = rest[:n0], rest[n0:n0 + 56], rest[n0 + 56:]
    return verify(top, pub1, s0) and verify(pub1, msg, s1)


if __name__ == "__main__":
    text = open(sys.argv[1]).read()
    ok = True
    # Test case 2: regenerate the top-level public key from SEED and I (Appendix A), then verify.
    seed = bytes.fromhex("558b8966c48ae9cb898b423c83443aae014a72f1b1ab5cc85cf1d892903b5439")
    I = bytes.fromhex("d08fabd4a2091ff0a8cb4ed834e74534")
    T = keygen(I, seed, 10, 4)
    want = bytes.fromhex("32a58885cd9ba0431235466bff9651c6c92124404d45fa53cf161c28f1ad5a8e")
    print("test case 2 top-level key from SEED:", "OK" if T[1] == want else "MISMATCH")
    ok &= T[1] == want
    for n in (1, 2):
        pub = rfc_hex(text, f"Test Case {n} Public Key", f"Test Case {n} Message")
        msg = rfc_hex(text, f"Test Case {n} Message", f"Test Case {n} Signature")
        sig = rfc_hex(text, f"Test Case {n} Signature", "Test Case 2 Private Key" if n == 1 else "Acknowledgements")
        r = hss_verify(pub, msg, sig)
        print(f"test case {n} HSS signature ({len(sig)} bytes):", "VALID" if r else "INVALID")
        ok &= r
    sys.exit(0 if ok else 1)
