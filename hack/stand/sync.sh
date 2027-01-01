#!/usr/bin/env bash
# Copies the working tree into the stand guest at ~/siliconetes.
set -euo pipefail
root="$(cd "$(dirname "$0")/../.." && pwd)"
t=$(mktemp -d)/src.tgz
tar -C "$root" --exclude=obj_dir --exclude='*.o' --exclude='*.a' --exclude=./bin --exclude=./hardware \
  --exclude=./eda --exclude=./logs --exclude=.git -czf "$t" .
K="kubectl --context admin@workshop --kubeconfig $HOME/workshop.txt -n tenant-silicon"
$K cp "$t" silicon-stand:/work/src.tgz
$K exec silicon-stand -- scp -q -i /work/vm/id_ed25519 -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null \
  -P 2222 /work/src.tgz tim@127.0.0.1:/tmp/src.tgz
"$root/hack/stand/gx.sh" 'mkdir -p ~/siliconetes && tar -C ~/siliconetes -xzf /tmp/src.tgz && echo synced'
