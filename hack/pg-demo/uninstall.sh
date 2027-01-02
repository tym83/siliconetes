#!/usr/bin/env bash
# Stand guest: removes the demo objects and the CRD and stops the card firmware.
set -uo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
. "$here/env.sh"
k delete -f "$here/manifests/example-postgres.yaml" --ignore-not-found
k delete -f "$here/manifests/postgres-crd.yaml" --ignore-not-found
[ -f "$WORK/pgcard.pid" ] && kill "$(cat "$WORK/pgcard.pid")" 2>/dev/null
exit 0
