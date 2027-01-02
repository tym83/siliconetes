#!/bin/sh
# Builds the card model and runs the Go tests: pkg/kvcard (crc16_slot against
# the cluster spec, string2ll, key limits, table rebuild) and
# cmd/siliconetes-kvcard (go-redis v9 over RESP2 and RESP3, AUTH, 100k keys,
# the Valkey controller with fake API clients and, with VALKEY_ADDR set, a
# differential run against a real Valkey server). Logs in logs/kvcard/.
set -u
cd "$(dirname "$0")/../.."
L=logs/kvcard
mkdir -p "$L"
export GOFLAGS="-mod=mod -p=2"
{ echo "\$ make -C emu/kvcard lint"; date -u; nice make -s -C emu/kvcard lint; echo "exit=$?"; } >"$L/emu-lint.log" 2>&1
nice make -s -C emu/kvcard -j2 >/dev/null
{ echo "\$ go test -count=1 -v ./pkg/kvcard/"; date -u; nice go test -count=1 -v ./pkg/kvcard/; echo "exit=$?"; } >"$L/pkg-go-tests.log" 2>&1
tail -2 "$L/pkg-go-tests.log"
{ echo "\$ (cd cmd/siliconetes-kvcard && VALKEY_ADDR=${VALKEY_ADDR:-} go test -count=1 -v .)"; date -u
  if [ -n "${VALKEY_ADDR:-}" ]; then echo "reference server: $(${VCLI:-valkey-cli} -u redis://$VALKEY_ADDR info server | grep -E 'valkey_version')"; fi
  (cd cmd/siliconetes-kvcard && nice go test -count=1 -v .); echo "exit=$?"; } >"$L/cmd-go-tests.log" 2>&1
tail -2 "$L/cmd-go-tests.log"
