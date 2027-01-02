#!/usr/bin/env python3
"""NVM images for tb_boot_sig: boot_ctrl with SIG=1 must verify an LMS signature over
SHA-256(firmware || bundle). Writes boot_sig.txt (pk I, root) and nvm<n>.hex per scenario."""
import hashlib
import os
import struct
import sys

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import lms_ref as L

SEED = hashlib.sha256(b"siliconetes root of trust test seed").digest()
I = hashlib.sha256(b"siliconetes I").digest()[:16]
T = L.keygen(I, SEED, 10, 4)

fw = [0x10000000 + 0x01010101 * i for i in range(20)]
bundle = list(struct.unpack(">12I", b"apiVersion: v1\nkind: DesiredState\nspec: {}\n".ljust(48, b"\n")))
def be(words):
    return b"".join(struct.pack(">I", w) for w in words)
digest = hashlib.sha256(be(fw + bundle)).digest()
sig = L.sign(I, SEED, T, 3, digest, 10, 4)
pub = struct.pack(">II", 6, 3) + I + T[1]
assert L.verify(pub, digest, sig)
sigw = list(struct.unpack(">627I", sig))

def image(fw_, bd_, sg):
    return [0x4B534231, (len(fw_) << 16) | len(bd_)] + fw_ + bd_ + sg + [0xAAAA0000 + i for i in range(8)]

good = image(fw, bundle, sigw)
bad_bundle = list(bundle); bad_bundle[3] ^= 0x00000100            # the signed bundle was changed
bad_sig = list(sigw); bad_sig[10 + 8 * 40 + 2] ^= 0x80000000       # chain y[40] corrupted
scen = [("valid signature", good), ("bundle changed after signing", image(fw, bad_bundle, sigw)),
        ("signature word corrupted", image(fw, bundle, bad_sig)),
        ("signature from another key", image(fw, bundle, list(struct.unpack(">627I",
            L.sign(I, hashlib.sha256(b"other seed").digest(), L.keygen(I, hashlib.sha256(b"other seed").digest(), 10, 4), 3, digest, 10, 4)))))]
with open("boot_sig.txt", "w") as f:
    f.write(f"{I.hex()} {T[1].hex()} {2 + len(fw) + len(bundle) + 627:x} {digest.hex()}\n")
for n, (name, img) in enumerate(scen):
    with open(f"nvm{n}.hex", "w") as g:
        g.write("\n".join(f"{w:08x}" for w in img) + "\n")
    print(f"scenario {n}: {name} ({len(img)} words)")
