#!/usr/bin/env bash
# Stand guest: creates the demo workload (the nodes pull the images themselves; "kind load" fails
# on multi-platform images that docker pulled for one platform only).
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
. "$here/env.sh"
AGNHOST=${AGNHOST:-registry.k8s.io/e2e-test-images/agnhost:2.56}
BUSYBOX=${BUSYBOX:-busybox:1.37}
sed "s|AGNHOST|$AGNHOST|; s|BUSYBOX|$BUSYBOX|" "$here/demo.yaml" | k apply -f -
k -n shop wait --for=condition=Ready pod/web pod/frontend --timeout=180s
k -n guest wait --for=condition=Ready pod/frontend --timeout=180s
k get pods -n shop -o wide; k get pods -n guest -o wide
