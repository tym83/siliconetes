#!/usr/bin/env bash
# The GitOps card as a hot-plug device of the kube-silicon VM. kube-apiserver v1.38.0 runs with the
# VM's object store unit as its storage (apiserver.sh); the card is inserted into slot 1 with QMP
# device_add, runs its RTL self-test (SHA-1 core, YAML lexer, reconcile engine) and starts its
# firmware, which follows a git repository and applies it. Then the steps of the existing GitOps
# card demo (hack/gitops-demo/run.sh) run against this API server: apply, scale in git, drift
# correction, pruning, and a compromised mirror that the card refuses. The card is removed with
# device_del, and a commit made afterwards is no longer applied.
set -uo pipefail
. "$(dirname "$0")/env.sh"
. "$(dirname "$0")/lib.sh"
S=$(dirname "$0")
d=$KS_RUN/q7-gitops
date -u
"$S/keys.sh" >/dev/null
rm -rf "$d"; mkdir -p "$d"
echo "== power-on, then kube-apiserver on the VM's object store unit"
"$S/vm.sh" q7-gitops --journal "$d/nvm.journal" --keep
"$S/apiserver.sh" start q7-gitops || { "$S/vm-stop.sh" q7-gitops; exit 1; }
export KUBECONFIG=$d/kubeconfig
mark "$d/serial.log"
REPO=$d/repo CACHE=$d/cache
mkdir -p "$REPO/apps" && cd "$REPO" && git init -q -b main && git config user.email demo@siliconetes.dev && git config user.name demo
cat > apps/namespace.yaml <<'Y'
apiVersion: v1
kind: Namespace
metadata:
  name: demo
Y
cat > apps/web.yaml <<'Y'
apiVersion: apps/v1
kind: Deployment
metadata:
  name: web
  namespace: demo
  labels: {app: web}
spec:
  replicas: 2
  selector:
    matchLabels: {app: web}
  template:
    metadata:
      labels: {app: web}
    spec:
      containers:
      - name: web
        image: registry.k8s.io/e2e-test-images/agnhost:2.53
        args: ["netexec", "--http-port=8080"]
Y
cat > apps/config.yaml <<'Y'
apiVersion: v1
kind: ConfigMap
metadata:
  name: web-config
  namespace: demo
data:
  greeting: "hello from git"
Y
git add -A && git commit -q -m "web app" && cd - >/dev/null
echo "== git repository"
git -C "$REPO" log --oneline; ls "$REPO/apps"
LOG=$d/gitops.log
"$KS_BIN/ks-vfu-gitops" -socket "$d/gitops0.sock" -info "GitOps card: repository repo, branch main, path apps" -- \
  "$KS_BIN/siliconetes-gitops" --repo "$REPO" --path apps --name demo --cache "$CACHE" --interval 3s > "$LOG" 2>&1 &
echo "$(cat "$d/pids") $!" > "$d/pids"
wait_sock "$d/gitops0.sock"
wait_for() { for _ in $(seq 60); do eval "$1" >/dev/null 2>&1 && return 0; sleep 1; done; echo "timeout: $1"; return 1; }
cardlog() { sleep "${1:-4}"; grep -E "commit|CREATE|UPDATE|SCALE|DELETE|integrity|refus|error" "$LOG" | tail -n "${2:-6}" | sed -E 's/^time="[^"]*" level=//'; }
res() { if eval "$1" >/dev/null 2>&1; then echo "PASS  $2"; else echo "FAIL  $2"; echo FAIL >> "$d/failed"; fi; }
echo
echo "== QMP device_add: GitOps card into slot 1"
card_add q7-gitops gitops0 1 "$d/gitops0.sock"
wait_log "$d/serial.log" "card event: card ready" 30
since "$d/serial.log"
echo "== card server: RTL self-test at insertion"
grep -E "insertion|firmware started|state" "$LOG"
echo
echo "== the card applies the repository to the API server"
wait_for "kubectl -n demo get deploy web"
cardlog 4 8
kubectl -n demo get deploy,cm
res "kubectl -n demo get cm web-config" "namespace, Deployment and ConfigMap from git are in the API"
echo "-- they are stored in the VM's object store unit"
"$KS_BIN/ectl" 127.0.0.1:23790 /registry/deployments/demo/ 2>/dev/null
echo
echo "== scale in git: 3 replicas"
sed -i 's/replicas: 2/replicas: 3/' "$REPO/apps/web.yaml" && git -C "$REPO" commit -qam "scale web to 3"
wait_for "[ \$(kubectl -n demo get deploy web -o jsonpath={.spec.replicas}) = 3 ]"
cardlog 2 3
res "[ \$(kubectl -n demo get deploy web -o jsonpath={.spec.replicas}) = 3 ]" "replicas follow git (3)"
echo "== drift: the Deployment is scaled by hand to 5"
kubectl -n demo scale deploy web --replicas=5
wait_for "[ \$(kubectl -n demo get deploy web -o jsonpath={.spec.replicas}) = 3 ]"
cardlog 2 3
res "[ \$(kubectl -n demo get deploy web -o jsonpath={.spec.replicas}) = 3 ]" "the card corrects the drift back to 3"
echo "== the ConfigMap is removed from git: the card prunes it"
git -C "$REPO" rm -q apps/config.yaml && git -C "$REPO" commit -qm "drop config"
wait_for "! kubectl -n demo get cm web-config"
cardlog 2 3
res "! kubectl -n demo get cm web-config" "pruned"
echo "== a compromised mirror serves different bytes for the same blob id"
BLOB=$(git -C "$CACHE" rev-parse main:apps/web.yaml)
EVIL=$(sed 's#agnhost:2.53#evil.example/miner:latest#' "$REPO/apps/web.yaml" | git -C "$CACHE" hash-object -w --stdin)
git -C "$CACHE" replace -f "$BLOB" "$EVIL"
git -C "$CACHE" cat-file blob "$BLOB" | grep image
sleep 7
cardlog 0 3
res "[ \"\$(kubectl -n demo get deploy web -o jsonpath='{.spec.template.spec.containers[0].image}')\" = registry.k8s.io/e2e-test-images/agnhost:2.53 ]" "the SHA-1 core caught the substituted blob; the image is unchanged"
git -C "$CACHE" replace -d "$BLOB" >/dev/null
echo
echo "== QMP device_del: the card leaves slot 1"
card_del q7-gitops gitops0
sleep 1
since "$d/serial.log"
grep -E "stopped|removed" "$LOG" | tail -3
echo "== without the card, a new commit is not applied"
sed -i 's/replicas: 3/replicas: 4/' "$REPO/apps/web.yaml" && git -C "$REPO" commit -qam "scale web to 4"
sleep 8
res "[ \$(kubectl -n demo get deploy web -o jsonpath={.spec.replicas}) = 3 ]" "replicas stay at 3 after the card was removed"
echo "== insert it again into slot 2: the commit is applied"
card_add q7-gitops gitops1 2 "$d/gitops0.sock"
wait_for "[ \$(kubectl -n demo get deploy web -o jsonpath={.spec.replicas}) = 4 ]"
since "$d/serial.log" | grep -E "slot 2"
res "[ \$(kubectl -n demo get deploy web -o jsonpath={.spec.replicas}) = 4 ]" "after re-insertion the card applies the pending commit (4)"
card_del q7-gitops gitops1
[ -f "$d/failed" ] && echo "RESULT: FAIL" || echo "RESULT: PASS"
"$S/apiserver.sh" stop q7-gitops
"$S/vm-stop.sh" q7-gitops
