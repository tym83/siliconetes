#!/usr/bin/env bash
# Workstation: copies a finished hydrophone run from the stand guest into logs/conformance/<name>/
# and prints the pass/fail counts from the junit report. Usage: collect-conformance.sh conformance-1
set -euo pipefail
name=${1:?run name}
root="$(cd "$(dirname "$0")/../.." && pwd)"
out="$root/logs/conformance/$name"
mkdir -p "$out"
K="kubectl --context admin@workshop --kubeconfig $HOME/workshop.txt -n tenant-silicon"
"$root/hack/stand/gx.sh" "cd ~/siliconetes && tar -czf /tmp/$name.tgz -C results/$name . -C ~/siliconetes/logs hydrophone-${name#conformance-}.log"
$K exec silicon-stand -- scp -q -i /work/vm/id_ed25519 -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null \
  -P 2222 tim@127.0.0.1:/tmp/$name.tgz /work/$name.tgz
$K cp silicon-stand:/work/$name.tgz "$out/$name.tgz" >/dev/null
tar -C "$out" -xzf "$out/$name.tgz" && mv "$out/$name.tgz" "/tmp/claude-1000/s/734750697487/scratchpad/$name.tgz"
ls -la "$out"
python3 - "$out" <<'PY'
import glob, sys, xml.etree.ElementTree as ET
for f in glob.glob(sys.argv[1] + "/**/junit*.xml", recursive=True):
    r = ET.parse(f).getroot()
    suites = [r] if r.tag == "testsuite" else r.findall("testsuite")
    t = sum(int(s.get("tests", 0)) for s in suites)
    fl = sum(int(s.get("failures", 0)) for s in suites)
    sk = sum(int(s.get("skipped", 0)) for s in suites)
    er = sum(int(s.get("errors", 0)) for s in suites)
    print(f"{f}: tests={t} failures={fl} errors={er} skipped={sk} run={t - sk} passed={t - sk - fl - er}")
    for s in suites:
        for c in s.findall("testcase"):
            if c.find("failure") is not None:
                print("FAIL:", c.get("name"))
PY
