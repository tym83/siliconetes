#!/usr/bin/env bash
# Runs on the workstation: builds bin/siliconetes-netcard and copies it to ~/siliconetes-netcard in the
# stand guest (hack/stand/sync.sh excludes bin/), then syncs the tree for the scripts.
set -euo pipefail
root="$(cd "$(dirname "$0")/../.." && pwd)"
"$root/hack/netcard-demo/build.sh"
K="kubectl --context admin@workshop --kubeconfig $HOME/workshop.txt -n tenant-silicon"
$K cp "$root/bin/siliconetes-netcard" silicon-stand:/work/siliconetes-netcard
$K exec silicon-stand -- scp -q -i /work/vm/id_ed25519 -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null \
  -P 2222 /work/siliconetes-netcard tim@127.0.0.1:siliconetes-netcard
"$root/hack/stand/sync.sh"
"$root/hack/stand/gx.sh" 'chmod +x ~/siliconetes-netcard && ls -la ~/siliconetes-netcard'
