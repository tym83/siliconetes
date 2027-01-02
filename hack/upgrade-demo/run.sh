#!/usr/bin/env bash
# Live minor upgrade of the control plane of the Kubernetes computer (v1.37 -> v1.38) under the
# version-skew policy, with the emulated chip as the only object store. Kubelets stay on the old
# release (allowed by the skew policy) until kubelets.sh, so rollback.sh can still go back.
# Runs in the stand guest. FROM/TO override the versions.
set -u
cd "$(dirname "$0")/../.."
ROOT=$PWD
FROM=${FROM:-v1.37.0}
TO=${TO:-v1.38.0}
LOG=$ROOT/logs/upgrade
mkdir -p "$LOG" /tmp/upgrade-bin
K="kubectl --context kind-upgrade"
say() { printf '\n\033[1;36m# %s\033[0m\n' "$*"; sleep 1; }
run() { printf '\033[1;33m$ %s\033[0m\n' "$*"; eval "$@"; }
CPS="upgrade-control-plane upgrade-control-plane2 upgrade-control-plane3"
WORKERS="upgrade-worker upgrade-worker2"

for b in kubeadm kubelet kubectl; do
  [ -x /tmp/upgrade-bin/$b ] || curl -fsSL -o /tmp/upgrade-bin/$b "https://dl.k8s.io/release/$TO/bin/linux/amd64/$b" && chmod +x /tmp/upgrade-bin/$b
done

say "The machine runs Kubernetes $FROM: three API servers and two workers, one emulated chip"
run "$K get nodes"
run "$K get --raw /version | grep gitVersion"

say "A workload that must keep running, and a probe that calls the API every 100 ms"
$K create deployment web --image=registry.k8s.io/e2e-test-images/agnhost:2.53 --replicas=4 -- /agnhost netexec --http-port=8080 >/dev/null
$K rollout status deploy/web --timeout=180s
bash "$ROOT/hack/upgrade-demo/probe.sh" "$LOG/probe.log" &
PROBE=$!
$K get pods -w --output-watch-events > "$LOG/pods-watch.log" 2>&1 &
WATCH=$!

say "Bank A: a consistent image of the chip's NVM before the upgrade"
run "curl -s 'localhost:8080/snapshot?path=/var/lib/siliconetes/bank-a.journal'"

say "Upgrade the first control-plane node: kubeadm upgrade apply $TO"
docker cp /tmp/upgrade-bin/kubeadm upgrade-control-plane:/usr/bin/kubeadm
run "docker exec upgrade-control-plane kubeadm upgrade apply $TO --yes --ignore-preflight-errors=all > $LOG/kubeadm-apply.log 2>&1; tail -3 $LOG/kubeadm-apply.log"
for n in upgrade-control-plane2 upgrade-control-plane3; do
  say "Upgrade $n: kubeadm upgrade node"
  docker cp /tmp/upgrade-bin/kubeadm $n:/usr/bin/kubeadm
  run "docker exec $n kubeadm upgrade node > $LOG/kubeadm-node-$n.log 2>&1; tail -1 $LOG/kubeadm-node-$n.log"
done
sleep 20
run "$K get nodes"
run "$K get --raw /version | grep gitVersion"
run "$K get deploy web"
kill $PROBE $WATCH 2>/dev/null
say "API availability during the upgrade"
run "echo \"requests: \$(wc -l < $LOG/probe.log), failed: \$(grep -c FAIL $LOG/probe.log)\""
run "awk '{print \$3}' $LOG/probe.log | uniq -c"
