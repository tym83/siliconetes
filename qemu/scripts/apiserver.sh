#!/usr/bin/env bash
# Starts a kube-apiserver (v1.38.0) whose storage is the object store unit of a running
# kube-silicon VM, reached through the unit's etcd v3 test port (127.0.0.1:23790). The cards'
# firmware (GitOps, PostgreSQL) talks to this API server, so every object they read or write
# lives in the VM's object store engine.
#   apiserver.sh start <name>   (port 26443, kubeconfig $KS_RUN/<name>/kubeconfig)
#   apiserver.sh stop <name>
set -euo pipefail
. "$(dirname "$0")/env.sh"
op=$1 name=$2
d=$KS_RUN/$name/apiserver
KS_APISERVER=${KS_APISERVER:-$HOME/qks-tools/kube-apiserver}
case $op in
start)
  mkdir -p "$d"
  [ -f "$d/sa.key" ] || openssl genrsa -out "$d/sa.key" 2048 2>/dev/null
  tok=$(head -c 16 /dev/urandom | od -An -tx1 | tr -d ' \n')
  echo "$tok,admin,admin,system:masters" > "$d/tokens.csv"
  "$KS_APISERVER" --etcd-servers=http://127.0.0.1:23790 --storage-backend=etcd3 \
    --bind-address=127.0.0.1 --secure-port=26443 --cert-dir="$d/certs" \
    --token-auth-file="$d/tokens.csv" --authorization-mode=RBAC \
    --service-account-issuer=https://kubernetes.default.svc --service-account-key-file="$d/sa.key" \
    --service-account-signing-key-file="$d/sa.key" --service-cluster-ip-range=10.96.0.0/16 \
    --enable-priority-and-fairness=false --watch-cache=false --v=1 > "$d/apiserver.log" 2>&1 &
  echo $! > "$d/pid"
  cat > "$KS_RUN/$name/kubeconfig" <<K
apiVersion: v1
kind: Config
clusters:
- name: ks
  cluster: {server: "https://127.0.0.1:26443", insecure-skip-tls-verify: true}
users:
- name: admin
  user: {token: "$tok"}
contexts:
- name: ks
  context: {cluster: ks, user: admin}
current-context: ks
K
  for i in $(seq 120); do
    kubectl --kubeconfig "$KS_RUN/$name/kubeconfig" get --raw /readyz >/dev/null 2>&1 && { echo "kube-apiserver ready (storage: the VM's object store unit)"; exit 0; }
    sleep 1
  done
  echo "kube-apiserver did not become ready"; tail -20 "$d/apiserver.log"; exit 1;;
stop)
  if [ -f "$d/pid" ]; then
    p=$(cat "$d/pid"); kill "$p" 2>/dev/null || true
    for i in $(seq 50); do kill -0 "$p" 2>/dev/null || break; sleep 0.2; done
  fi
  echo "kube-apiserver stopped";;
esac
