#!/usr/bin/env bash
# Runs on the workstation: builds bin/siliconetes-devd and copies it to ~/siliconetes-devd in the stand guest
# (hack/stand/sync.sh excludes bin/).
set -euo pipefail
root="$(cd "$(dirname "$0")/../.." && pwd)"
"$root/hack/gpu-demo/build.sh"
K="kubectl --context admin@workshop --kubeconfig $HOME/workshop.txt -n tenant-silicon"
$K cp "$root/bin/siliconetes-devd" silicon-stand:/work/siliconetes-devd
$K exec silicon-stand -- scp -q -i /work/vm/id_ed25519 -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null \
  -P 2222 /work/siliconetes-devd tim@127.0.0.1:siliconetes-devd.new
"$root/hack/stand/gx.sh" 'chmod +x ~/siliconetes-devd.new && mv -f ~/siliconetes-devd.new ~/siliconetes-devd && ~/siliconetes-devd selftest | tail -1'
