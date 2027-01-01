#!/usr/bin/env bash
# Runs a command in the stand guest: hack/stand/gx.sh 'kubectl get nodes'
exec kubectl --context admin@workshop --kubeconfig ~/workshop.txt -n tenant-silicon exec -i silicon-stand -- \
  ssh -q -i /work/vm/id_ed25519 -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o ServerAliveInterval=30 \
  -p 2222 tim@127.0.0.1 "$@"
