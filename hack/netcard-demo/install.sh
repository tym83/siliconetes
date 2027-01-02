#!/usr/bin/env bash
# Stand guest: makes the network card the only NetworkPolicy enforcement of the kind cluster and
# starts the card firmware in every node container.
#
# kind's kindnetd (kindest/kindnetd:v20260820-69b56db7 in kindest/node:v1.38.0) embeds
# kube-network-policies and has no flag to turn it off: it starts its policy controller when its
# NetworkPolicy informer sees the first object. Removing networkpolicies from the kindnet
# ClusterRole makes that informer fail to list, so the controller never starts after a restart
# of the DaemonSet; the nftables table it left behind is then deleted. uninstall.sh reverts this.
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
. "$here/env.sh"
mkdir -p "$WORK"
echo "== disable kindnet's NetworkPolicy enforcement"
# keep the first saved copy: a second install must not save the already reduced role
[ -f "$WORK/kindnet-clusterrole.orig.json" ] || k get clusterrole kindnet -o json > "$WORK/kindnet-clusterrole.orig.json"
jq 'del(.metadata.resourceVersion, .metadata.uid, .metadata.creationTimestamp, .metadata.managedFields)
    | .rules |= map(select((.resources // []) | index("networkpolicies") | not))' \
  "$WORK/kindnet-clusterrole.orig.json" | k replace -f -
k -n kube-system rollout restart ds kindnet
k -n kube-system rollout status ds kindnet --timeout=180s
for n in $NODES; do
  docker exec "$n" sh -c 'nft delete table inet kindnet-network-policies 2>/dev/null; nft list tables' | sed "s/^/$n: /"
done
sleep 15
for n in $NODES; do
  if docker exec "$n" nft list tables | grep -q kindnet-network-policies; then
    echo "kindnet recreated its NetworkPolicy table on $n"; exit 1
  fi
done
k -n kube-system logs ds/kindnet --since=60s 2>/dev/null | grep -i -m2 networkpolic || true
echo "kindnet NetworkPolicy enforcement is off on all nodes"
echo "== card firmware identity (read-only RBAC) and token"
k apply -f "$here/rbac.yaml"
k -n kube-system create token siliconetes-netcard --duration=48h > "$WORK/token"
echo "== install and start the card firmware on every node"
for n in $NODES; do
  card_stop "$n"
  docker cp "$NC_BIN" "$n":/usr/local/bin/siliconetes-netcard
  docker exec "$n" mkdir -p /etc/siliconetes-netcard /var/log/siliconetes-netcard
  docker cp "$WORK/token" "$n":/etc/siliconetes-netcard/token
  docker exec "$n" sh -c ': > /var/log/siliconetes-netcard/firmware.log; : > /var/log/siliconetes-netcard/flows.jsonl'
  card_start "$n" ${CARD_FLAGS:---quiet}
done
for n in $NODES; do
  card_wait "$n"
  docker exec "$n" grep -v ' -> ' /var/log/siliconetes-netcard/firmware.log | sed "s/^/$n: /"
done
