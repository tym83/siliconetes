#!/usr/bin/env bash
# Stand guest: removes the example object and the CRD and stops the card model.
set -uo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
. "$here/env.sh"
k delete -f "$here/manifests/example-valkey.yaml" --ignore-not-found
k delete -f "$here/manifests/valkey-crd.yaml" --ignore-not-found
if [ -f "$WORK/kvcard.pid" ]; then kill "$(cat "$WORK/kvcard.pid")" 2>/dev/null; fi
