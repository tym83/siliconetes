#!/usr/bin/env bash
# Stand guest: loads the demo images into the nodes and creates the demo workload.
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
. "$here/env.sh"
AGNHOST=${AGNHOST:-registry.k8s.io/e2e-test-images/agnhost:2.56}
BUSYBOX=${BUSYBOX:-busybox:1.37}
for img in "$AGNHOST" "$BUSYBOX"; do
  docker image inspect "$img" >/dev/null 2>&1 || docker pull -q "$img"
  kind load docker-image "$img" --name "$CLUSTER" >/dev/null
done
sed "s|AGNHOST|$AGNHOST|; s|BUSYBOX|$BUSYBOX|" "$here/demo.yaml" | k apply -f -
k -n shop wait --for=condition=Ready pod/web pod/frontend --timeout=180s
k -n guest wait --for=condition=Ready pod/frontend --timeout=180s
k get pods -n shop -o wide; k get pods -n guest -o wide
