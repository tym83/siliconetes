#!/usr/bin/env bash
# Stand guest: stops the card firmware, removes its nftables table and restores kindnet's
# NetworkPolicy enforcement (its ClusterRole as saved by install.sh).
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
. "$here/env.sh"
for n in $NODES; do
  card_stop "$n"
  sleep 1
  docker exec "$n" siliconetes-netcard nft-off || true
done
if [ -f "$WORK/kindnet-clusterrole.orig.json" ]; then
  jq 'del(.metadata.resourceVersion, .metadata.uid, .metadata.creationTimestamp, .metadata.managedFields)' \
    "$WORK/kindnet-clusterrole.orig.json" | k replace -f -
  rm -f "$WORK/kindnet-clusterrole.orig.json"
  k -n kube-system rollout restart ds kindnet
  k -n kube-system rollout status ds kindnet --timeout=180s
fi
k delete -f "$here/rbac.yaml" --ignore-not-found
