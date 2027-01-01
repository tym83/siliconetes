#!/usr/bin/env python3
"""Generate sim/yaml/vectors.txt from the manifests in sim/yaml/manifests/.

Line formats (hex fields):
  0 <last> <byte>                      one input byte; last=1 ends a stream
  1 <type> <style> <offset> <length>   one expected token, in order
Expected tokens come from yaml_ref.py. After the four manifests the file holds
FUZZ random streams over the characters that drive the lexer state machine
(fixed seed), including deep nesting that overflows the indentation stack.
"""
import os, random, sys
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import yaml_ref

STREAMS = ["deployment.yaml", "configmap.yaml", "object.json", "unsupported.yaml"]
FUZZ = 400
ALPHABET = [" "] * 8 + ["\n"] * 4 + list("-:#'\"{}[],&|>!ab1.\t\r\\") + ["- ", ": ", "---", "  ", "\n  "]

def fuzz_streams():
    rnd = random.Random(20270101)
    out = []
    for i in range(FUZZ):
        n = rnd.randint(1, 40)
        s = "".join(rnd.choice(ALPHABET) for _ in range(n))
        out.append(("fuzz%03d" % i, s.encode()))
    deep = "".join(" " * (2 * d) + "k%d:\n" % d for d in range(20)) + "- " * 20 + "x\n"
    out.append(("deep", deep.encode()))
    return out

def main():
    here = os.path.dirname(os.path.abspath(__file__))
    lines = []
    inputs = [(n, open(os.path.join(here, "manifests", n), "rb").read()) for n in STREAMS]
    total = {}
    for name, data in inputs + fuzz_streams():
        toks = yaml_ref.lex(data)
        for i, b in enumerate(data):
            lines.append("0 %x %02x" % (1 if i == len(data) - 1 else 0, b))
        for t, s, o, ln in toks:
            lines.append("1 %x %x %x %x" % (t, s, o, ln))
        kinds = {}
        for t, *_ in toks:
            kinds[yaml_ref.NAMES[t]] = kinds.get(yaml_ref.NAMES[t], 0) + 1
        if name.startswith("fuzz"):
            for k, v in kinds.items():
                total[k] = total.get(k, 0) + v
            continue
        print("%-17s bytes=%4d tokens=%3d %s" % (name, len(data), len(toks),
              " ".join("%s=%d" % kv for kv in sorted(kinds.items()))))
    print("fuzz x%d        %s" % (FUZZ, " ".join("%s=%d" % kv for kv in sorted(total.items()))))
    with open(os.path.join(here, "vectors.txt"), "w") as f:
        f.write("\n".join(lines) + "\n")

if __name__ == "__main__":
    main()
