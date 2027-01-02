#!/usr/bin/env bash
# Workstation: copies files from the stand guest (paths relative to ~/siliconetes) into the same paths here.
# Usage: fetch.sh logs/gitops/card.log logs/gitops/gitops-demo.cast
set -euo pipefail
root="$(cd "$(dirname "$0")/../.." && pwd)"
K="kubectl --context admin@workshop --kubeconfig $HOME/workshop.txt -n tenant-silicon"
t=fetch-$$.tgz
"$root/hack/stand/gx.sh" "cd ~/siliconetes && tar -czf /tmp/$t $*"
$K exec silicon-stand -- scp -q -i /work/vm/id_ed25519 -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null \
  -P 2222 tim@127.0.0.1:/tmp/$t /work/$t
$K cp silicon-stand:/work/$t "/tmp/claude-1000/s/734750697487/scratchpad/$t" >/dev/null
tar -C "$root" -xzf "/tmp/claude-1000/s/734750697487/scratchpad/$t"
for f in "$@"; do ls -la "$root/$f"; done
