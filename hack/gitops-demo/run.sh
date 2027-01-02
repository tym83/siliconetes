#!/usr/bin/env bash
# GitOps card demo (run in the stand guest, cluster kind-silicon on the emulated chip):
# a real git repository is reconciled by the card: SHA-1 core verifies every git object,
# the YAML lexer block tokenizes the manifests, the reconcile engine decides the actions.
set -u
export GIT_PAGER=cat PAGER=cat TERM=${TERM:-xterm-256color}
[ "$TERM" = dumb ] && export TERM=xterm-256color
cd "$(dirname "$0")/../.."
ROOT=$PWD
REPO=/tmp/gitops-demo/repo
CACHE=/tmp/gitops-demo/cache
LOG=$ROOT/logs/gitops/card.log
mkdir -p logs/gitops /tmp/gitops-demo
say() { printf '\n\033[1;36m# %s\033[0m\n' "$*"; sleep 1; }
run() { printf '\033[1;33m$ %s\033[0m\n' "$*"; eval "$@"; }
wait_for() { for _ in $(seq 60); do eval "$1" >/dev/null 2>&1 && return 0; sleep 1; done; echo "timeout: $1"; return 1; }
cardlog() { sleep "${1:-6}"; grep -E "commit|CREATE|UPDATE|SCALE|DELETE|integrity|refus|error" "$LOG" | tail -n "${2:-8}" | sed -E 's/^time="[^"]*" level=//'; }

kubectl delete ns demo --ignore-not-found --wait=true >/dev/null 2>&1
kubectl -n kube-system delete configmap siliconetes-gitops-demo --ignore-not-found >/dev/null 2>&1
[ -d "$REPO/.git" ] && mv "$REPO" "$REPO.old.$(date +%s)"
[ -d "$CACHE" ] && mv "$CACHE" "$CACHE.old.$(date +%s)"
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
        ports:
        - containerPort: 8080
---
apiVersion: v1
kind: Service
metadata:
  name: web
  namespace: demo
spec:
  selector: {app: web}
  ports:
  - port: 80
    targetPort: 8080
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
git add -A && git commit -q -m "web app" && cd "$ROOT"

say "A git repository with a namespace, a Deployment, a Service and a ConfigMap"
run "git -C $REPO log --oneline; ls $REPO/apps"
say "Insert the GitOps card: it follows the repository every 3 seconds"
"$ROOT/bin/siliconetes-gitops" --repo "$REPO" --path apps --name demo --cache "$CACHE" --interval 3s > "$LOG" 2>&1 &
CARD=$!
wait_for "kubectl -n demo get deploy web"
cardlog 4 8
run "kubectl -n demo get deploy,svc,cm"
say "Change the desired state in git: 3 replicas"
sed -i 's/replicas: 2/replicas: 3/' "$REPO/apps/web.yaml" && git -C "$REPO" commit -qam "scale web to 3"
run "git -C $REPO log --oneline -1"
wait_for "[ \$(kubectl -n demo get deploy web -o jsonpath={.spec.replicas}) = 3 ]"
cardlog 2 4
run "kubectl -n demo get deploy web"
say "Drift: someone scales the Deployment by hand"
run "kubectl -n demo scale deploy web --replicas=5"
wait_for "[ \$(kubectl -n demo get deploy web -o jsonpath={.spec.replicas}) = 3 ]"
cardlog 2 3
run "kubectl -n demo get deploy web"
say "Remove the ConfigMap from git: the card prunes it"
git -C "$REPO" rm -q apps/config.yaml && git -C "$REPO" commit -qm "drop config"
wait_for "! kubectl -n demo get cm web-config"
cardlog 2 3
run "kubectl -n demo get cm"
say "A compromised mirror serves different bytes for the same blob id"
BLOB=$(git -C "$CACHE" rev-parse main:apps/web.yaml)
EVIL=$(sed 's#agnhost:2.53#evil.example/miner:latest#' "$REPO/apps/web.yaml" | git -C "$CACHE" hash-object -w --stdin)
git -C "$CACHE" replace -f "$BLOB" "$EVIL"
run "git -C $CACHE cat-file blob $BLOB | grep image"
say "The card re-verifies every object on each pass and refuses the revision"
sleep 7
cardlog 0 3
run "kubectl -n demo get deploy web -o jsonpath='{.spec.template.spec.containers[0].image}{\"\\n\"}'"
git -C "$CACHE" replace -d "$BLOB" >/dev/null
kill $CARD
