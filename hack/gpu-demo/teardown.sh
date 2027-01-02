#!/usr/bin/env bash
# Stand guest: stops devd and the trace and removes every object the demo created.
set -uo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
. "$here/env.sh"
k delete namespace "$NS" --ignore-not-found --wait=true
docker exec "$NODE" sh -c 'pkill -f "[s]iliconetes-devd run"; rm -f /var/run/cdi/siliconetes-gpu-*.json /run/siliconetes-devd.sock'
pkill -f '[s]iliconetes-devd trace'
k delete resourceslices --field-selector spec.driver=gpu.siliconetes.io --ignore-not-found
k delete devicetaintrules --all --ignore-not-found
k delete deviceclass gpu.siliconetes.io mig.gpu.siliconetes.io --ignore-not-found
