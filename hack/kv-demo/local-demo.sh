#!/usr/bin/env bash
# Runs the card model without Kubernetes and drives it with valkey-cli,
# redis-cli and valkey-benchmark: a transcript of real clients on the card.
# Usage: local-demo.sh [PORT [REF_PORT]]   (VCLI, RCLI, VBENCH override the tool paths)
# With REF_PORT, the same valkey-benchmark runs also go to a real Valkey server
# on that port, for comparison.
set -uo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
. "$here/env.sh"
PORT=${1:-16379}
REF_PORT=${2:-}
RCLI=${RCLI:-$(command -v redis-cli || echo "$VCLI")}
say() { printf '\n# %s\n' "$*"; }
# tool paths are shown by name; benchmark progress lines (carriage returns) are dropped
show() { echo "$*" | sed -E 's#[^ ]*/(valkey-cli|redis-cli|valkey-benchmark|redis-benchmark|siliconetes-kvcard|kvcard-local.log)#\1#g'; }
run() { printf '$ %s\n' "$(show "$*")"; eval "$@" 2>&1 | tr '\r' '\n' | grep -v ' rps=' ; }
mkdir -p "$WORK"
[ -x "$ROOT/bin/siliconetes-kvcard" ] || build_kvcard >/dev/null
"$ROOT/bin/siliconetes-kvcard" serve --listen 127.0.0.1:$PORT --trace >"$WORK/kvcard-local.log" 2>&1 &
pid=$!
trap 'kill $pid 2>/dev/null' EXIT
sleep 2
C="$VCLI -p $PORT"
say "client tools"
run "$VCLI --version"
run "$RCLI --version"
run "$VBENCH --version"
say "RESP2 with valkey-cli: strings, options of SET, counters"
run "$C ping"
run "$C set user:1000 Ada"
run "$C get user:1000"
run "$C set user:1000 Grace NX"
run "$C set user:1000 Grace XX GET"
run "$C set nope v XX"
run "$C get nope"
run "$C incr visits"
run "$C incrby visits 41"
run "$C decrby visits 50"
run "$C set big 9223372036854775807"
run "$C incr big"
run "$C incr user:1000"
run "$C append user:1000 ' Hopper'"
run "$C strlen user:1000"
say "expiry: EX/PX, TTL/PTTL, EXPIRE with flags, PERSIST, lazy expiry on lookup"
run "$C set session:42 token PX 1500"
run "$C pttl session:42"
run "$C ttl user:1000"
run "$C ttl missing"
run "$C expire visits 100"
run "$C expire visits 50 GT"
run "$C expire visits 50 LT"
run "$C ttl visits"
run "$C incr visits"
run "$C ttl visits"
run "$C persist visits"
run "$C ttl visits"
run "sleep 1.6"
run "$C get session:42"
run "$C exists session:42"
say "multi-key commands, KEYS and SCAN with MATCH, DBSIZE"
run "$C mset fruit:apple 1 fruit:pear 2 fruit:plum 3 veg:leek 4"
run "$C mget fruit:apple fruit:fig veg:leek"
run "$C exists fruit:apple fruit:fig veg:leek"
run "$C keys 'fruit:p*'"
run "$C scan 0 match 'fruit:*' count 100"
run "$C --scan --pattern '*:[ap]*'"
run "$C dbsize"
run "$C del fruit:apple fruit:fig"
run "$C dbsize"
say "CLUSTER KEYSLOT on the crc16_slot block (examples from the Valkey documentation)"
run "$C cluster keyslot 123456789"
run "$C cluster keyslot somekey"
run "$C cluster keyslot 'foo{hash_tag}'"
run "$C cluster keyslot 'bar{hash_tag}'"
run "$C cluster keyslot '{user1000}.following'"
run "$C cluster keyslot '{user1000}.followers'"
run "$C cluster keyslot 'foo{}{bar}'"
say "RESP3 with valkey-cli -3 and redis-cli -3: HELLO map, null, verbatim INFO"
run "$C -3 hello 3"
run "$C -3 get no-such-key"
run "$RCLI -p $PORT -3 set resp3 ok"
run "$RCLI -p $PORT -3 get resp3"
run "$RCLI -p $PORT -3 info keyspace"
say "errors"
run "$C get"
run "$C set k v EX 0"
run "$C set k v EX 10 KEEPTTL"
run "$C select 1"
run "$C flushdb"
run "$C dbsize"
say "throughput with valkey-benchmark (50 clients; pipelines of 1 and 16)"
run "$VBENCH -p $PORT -t ping,set,get,incr,mset -n 20000 -r 100000 -q"
run "$VBENCH -p $PORT -t set,get,incr -n 100000 -r 100000 -P 16 -q"
run "$RCLI -p $PORT dbsize"
if [ -n "$REF_PORT" ]; then
  say "the same benchmark on a real Valkey server (software hash table) on port $REF_PORT, for comparison"
  run "$VCLI -p $REF_PORT info server | grep -E 'valkey_version|redis_version'"
  run "$VBENCH -p $REF_PORT -t ping,set,get,incr,mset -n 20000 -r 100000 -q"
  run "$VBENCH -p $REF_PORT -t set,get,incr -n 100000 -r 100000 -P 16 -q"
  run "$VCLI -p $REF_PORT flushall"
fi
say "INFO siliconetes: RTL clocks of the card"
run "$C info siliconetes"
say "the card log: one trace line per client command with its engine commands and RTL clocks"
run "grep -m 12 'trace' $WORK/kvcard-local.log"
