#!/usr/bin/env bash
# Stand guest: runs the upstream NetworkPolicy e2e tests (test/e2e/network/netpol at v1.38.0,
# focus "Netpol", SCTP skipped) from the Kubernetes test tarball against the kind cluster.
# Run it after install.sh, so the network card is the only NetworkPolicy enforcement.
#   hack/netcard-demo/e2e.sh [RUN_NAME]    results in $WORK/e2e-RUN_NAME/
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
. "$here/env.sh"
VER=${VER:-v1.38.0}
PAR=${PAR:-4}
name=${1:-card}
out="$WORK/e2e-$name"
mkdir -p "$WORK/k8s-test" "$out"
if [ ! -x "$WORK/k8s-test/kubernetes/test/bin/e2e.test" ]; then
  curl -fsSL "https://dl.k8s.io/$VER/kubernetes-test-linux-amd64.tar.gz" | tar -C "$WORK/k8s-test" -xz \
    kubernetes/test/bin/e2e.test kubernetes/test/bin/ginkgo
fi
bin="$WORK/k8s-test/kubernetes/test/bin"
"$bin/e2e.test" --version 2>/dev/null | head -1 || true
k config view --raw --minify > "$out/kubeconfig"
set +e
"$bin/ginkgo" --nodes="$PAR" --no-color --focus='\[sig-network\] Netpol' --skip='SCTP' \
  --junit-report="$out/junit.xml" --timeout=5h "$bin/e2e.test" -- \
  --kubeconfig="$out/kubeconfig" --provider=skeleton --report-dir="$out" --disable-log-dump \
  > "$out/e2e.log" 2>&1
rc=$?
set -e
echo "ginkgo exit code $rc" >> "$out/e2e.log"
tail -25 "$out/e2e.log"
python3 - "$out/junit.xml" <<'PY'
import sys, xml.etree.ElementTree as ET
r = ET.parse(sys.argv[1]).getroot()
cases = r.iter("testcase")
p = f = s = 0
failed = []
for c in cases:
    if c.find("skipped") is not None: s += 1
    elif c.find("failure") is not None or c.find("error") is not None:
        f += 1; failed.append(c.get("name"))
    else: p += 1
print(f"junit: {p} passed, {f} failed, {s} skipped")
for n in failed: print("FAILED:", n)
PY
