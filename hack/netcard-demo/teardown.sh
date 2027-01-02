#!/usr/bin/env bash
# Stand guest: removes the demo workload.
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
. "$here/env.sh"
k delete ns shop guest --ignore-not-found --wait=true
