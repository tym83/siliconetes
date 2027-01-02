#!/usr/bin/env python3
"""Generates vectors.txt for tb_ose_top: a Kubernetes-like sequence of object store commands.
Line: op len rev vptr vlen lease arg rev2 exp_status k0 k1 k2 k3  (hex, key = 4 little-endian words)."""
OPS = dict(GET=1, CREATE=2, UPDATE=3, DELETE=4, SCAN=5, HIST=6, SUB=7, COMPACT=8)
ST = dict(OK=0, NOTFOUND=1, EXISTS=2, MISMATCH=3, FULL=4, RINGFULL=5)

def words(k):
    b = k.encode().ljust(32, b"\0")
    return [int.from_bytes(b[i:i + 8], "little") for i in range(0, 32, 8)]

seq = [
    ("SUB", "/r/pods/", 1, 0, 0, 0, 0, 0, "OK"),           # lane 0: prefix /r/pods/
    ("SUB", "/r/svc/a", 3, 0, 0, 0, 1, 0, "OK"),           # lane 1: exact /r/svc/a
    ("CREATE", "/r/pods/ns/a", 0, 0x100, 10, 0, 0, 0, "OK"),      # rev 1
    ("CREATE", "/r/pods/ns/a", 0, 0x200, 10, 0, 0, 0, "EXISTS"),
    ("CREATE", "/r/pods/ns/b", 0, 0x300, 12, 0, 0, 0, "OK"),      # rev 2
    ("CREATE", "/r/svc/a", 0, 0x400, 8, 0, 0, 0, "OK"),           # rev 3
    ("UPDATE", "/r/pods/ns/a", 1, 0x500, 11, 0, 0, 0, "OK"),      # rev 4
    ("UPDATE", "/r/pods/ns/a", 1, 0x600, 11, 0, 0, 0, "MISMATCH"),
    ("GET", "/r/pods/ns/a", 0, 0, 0, 0, 0, 0, "OK"),
    ("GET", "/r/pods/ns/a", 1, 0, 0, 0, 0, 0, "OK"),              # historical read
    ("GET", "/r/pods/ns/zz", 0, 0, 0, 0, 0, 0, "NOTFOUND"),
    ("SCAN", "/r/pods/", 0, 0, 0, 0, 0, 0, "OK"),
    ("DELETE", "/r/pods/ns/b", 2, 0, 0, 0, 0, 0, "OK"),           # rev 5
    ("DELETE", "/r/pods/ns/b", 0, 0, 0, 0, 0, 0, "NOTFOUND"),
    ("SCAN", "/r/pods/", 0, 0, 0, 0, 0, 0, "OK"),
    ("SCAN", "/r/pods/", 3, 0, 0, 0, 0, 0, "OK"),                 # scan at revision 3
    ("HIST", "/r/pods/", 1, 0, 0, 0, 0, 5, "OK"),
    ("CREATE", "/r/pods/ns/b", 0, 0x700, 9, 0, 0, 0, "OK"),       # rev 6, re-create
    ("COMPACT", "", 5, 0, 0, 0, 0, 0, "OK"),
    ("GET", "/r/pods/ns/a", 0, 0, 0, 0, 0, 0, "OK"),
    ("CREATE", "/r/pods/ns/c", 0, 0x800, 9, 0, 0, 0, "OK"),       # rev 7 reuses a freed slot
    ("SCAN", "/r/", 0, 0, 0, 0, 0, 0, "OK"),
]
with open("vectors.txt", "w") as f:
    for op, key, rev, vptr, vlen, lease, arg, rev2, exp in seq:
        w = words(key)
        f.write(" ".join(f"{x:x}" for x in [OPS[op], len(key), rev, vptr, vlen, lease, arg, rev2, ST[exp]] + w) + "\n")
print(f"{len(seq)} vectors")

# ring occupancy (tb built with +define+RING_TEST, ring of 8 revisions: a change is refused with
# RINGFULL when rev + 1 - compact_rev > 7)
ring = [("CREATE", f"/r/k{i}", 0, 0x1000 + i, 4, 0, 0, 0, "OK") for i in range(7)]      # revs 1..7
ring += [("CREATE", "/r/k7", 0, 0x1100, 4, 0, 0, 0, "RINGFULL"),
         ("COMPACT", "", 4, 0, 0, 0, 0, 0, "OK"),
         ("CREATE", "/r/k7", 0, 0x1100, 4, 0, 0, 0, "OK")]                                   # rev 8
ring += [("CREATE", f"/r/k{i}", 0, 0x1000 + i, 4, 0, 0, 0, "OK") for i in range(8, 11)]  # revs 9..11
ring += [("CREATE", "/r/k11", 0, 0x1200, 4, 0, 0, 0, "RINGFULL"),
         ("UPDATE", "/r/k0", 1, 0x1300, 4, 0, 0, 0, "RINGFULL"),
         ("COMPACT", "", 20, 0, 0, 0, 0, 0, "OK"),                                          # floor = rev 11
         ("CREATE", "/r/k11", 0, 0x1200, 4, 0, 0, 0, "OK")]                                  # rev 12
assert len(ring) == 17
with open("vectors_ring.txt", "w") as f:
    for op, key, rev, vptr, vlen, lease, arg, rev2, exp in ring:
        w = words(key)
        f.write(" ".join(f"{x:x}" for x in [OPS[op], len(key), rev, vptr, vlen, lease, arg, rev2, ST[exp]] + w) + "\n")
print(f"{len(ring)} ring vectors")
