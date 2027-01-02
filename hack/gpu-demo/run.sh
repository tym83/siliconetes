#!/usr/bin/env bash
# The GPU hot-plug demo (stand guest, after setup.sh). Plug the emulated H100 into the node's expansion
# slot, watch it become a DRA ResourceSlice, run a pod on it, inject an uncorrectable ECC error, watch the
# device taint evict the pod, and unplug the card.
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
. "$here/env.sh"
say() { printf '\n\033[1;36m# %s\033[0m\n' "$*"; sleep "${PAUSE:-1.5}"; }
# shows `k` as kubectl and `card` as the node firmware's control command
run() {
  printf '\033[1;32m$\033[0m %s\n' "$(sed -E 's/^k /kubectl /; s/^card /siliconetes-devd ctl /; s/[|] k /| kubectl /g' <<<"$*")"
  eval "$@"
}
slices() {
  run k get resourceslices
  run "k get resourceslices -o json | jq -r -f $here/slices.jq"
}

say "Node $NODE has an empty expansion slot: its pool has no devices"
slices

say "Plug an H100 into slot 0 (the Verilated RTL of the bus and the card runs cycle by cycle)"
run card plug
sleep 1
say "Link training and enumeration, in cycles of the RTL clock"
run "docker exec $NODE grep rtl-phase /var/log/siliconetes-devd.log | tail -13 | sed -E 's/^.*delta=([0-9]+) name=\"(.*)\"/  +\\1 cycles  \\2/'"

say "The firmware published the card as a DRA ResourceSlice: the whole GPU and its MIG partitions"
slices
run "k get resourceslice $NODE-gpu.siliconetes.io-devices -o jsonpath='{range .spec.devices[0]}name: {.name}{\"\\n\"}productName: {.attributes.productName.string}{\"\\n\"}uuid: {.attributes.uuid.string}{\"\\n\"}memory: {.capacity.memory.value}{\"\\n\"}apiGroups: {.attributes.apiGroups.string}{\"\\n\"}{end}'"

say "A pod claims one GPU through a ResourceClaimTemplate"
run "k create namespace $NS --dry-run=client -o yaml | k apply -f - >/dev/null"
run k apply -f "$here/gpu-job.yaml"
printf '\033[1;32m$\033[0m kubectl -n %s get pod gpu-job -w\n' "$NS"
( exec kubectl --kubeconfig "$WORK/kubeconfig" -n "$NS" get pod gpu-job -w ) &
watcher=$!
k -n "$NS" wait --for=condition=Ready pod/gpu-job --timeout=120s >/dev/null
sleep 1; kill $watcher 2>/dev/null; wait $watcher 2>/dev/null || true
run k -n "$NS" get resourceclaims
run k -n "$NS" logs gpu-job

say "Inject an uncorrectable (double-bit) ECC error on the card: Xid 48"
printf '\033[1;32m$\033[0m kubectl -n %s get pod gpu-job -w &\n' "$NS"
( exec kubectl --kubeconfig "$WORK/kubeconfig" -n "$NS" get pod gpu-job -w --output-watch-events ) &
watcher=$!
sleep 1
run card dbe
k -n "$NS" wait --for=delete pod/gpu-job --timeout=120s >/dev/null || true
sleep 0.5; kill $watcher 2>/dev/null; wait $watcher 2>/dev/null || true
say "The firmware took the fault interrupt and tainted every device of the card with NoExecute; the taint evicted the pod"
slices
say "The pod and its ResourceClaim are gone"
run k -n "$NS" get pods,resourceclaims

say "Unplug the card (surprise removal): the pool is republished empty at a new generation"
run card unplug
sleep 1
run "docker exec $NODE grep 'rtl-phase event=unplug' /var/log/siliconetes-devd.log | tail -9 | sed -E 's/^.*delta=([0-9]+) name=\"(.*)\"/  +\\1 cycles  \\2/'"
slices
say "Done"
