#!/usr/bin/env bash
# Stand guest: the Valkey card demo (recorded by record.sh). Expects install.sh.
# A Valkey object becomes an instance on the card, valkey-cli connects with the
# password the card wrote into a Secret, and every key command reports the
# clocks it spent on the Verilated kv_probe engine.
set -uo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
. "$here/env.sh"
P=${PAUSE:-2}
say() { printf '\n\033[1;36m# %s\033[0m\n' "$*"; sleep "$P"; }
run() { printf '\033[1;32m$\033[0m %s\n' "$*"; eval "$@"; sleep 1; }

say "Kubernetes computer: a Valkey expansion card whose key lookups run on Verilated RTL"
run "k get crd valkeys.siliconetes.dev"
say "A Valkey object with the fields of Cozystack's Redis application"
run "cat $here/manifests/example-valkey.yaml"
run "k apply -f $here/manifests/example-valkey.yaml"
k wait --for=jsonpath='{.status.phase}'=Ready valkey/cache --timeout=60s >/dev/null
say "The card powered on an instance and wrote its password into Secret cache-auth"
run "k get valkey cache"
run "grep 'default/cache' $WORK/kvcard.log | head -2"
port=$(k get valkey cache -o jsonpath='{.status.port}')
pw=$(k get secret cache-auth -o jsonpath='{.data.password}' | base64 -d)
say "Without the password the card refuses; with it valkey-cli works"
run "$VCLI -p $port ping"
printf '\033[1;32m$\033[0m %s\n' "export REDISCLI_AUTH=\$(k get secret cache-auth -o jsonpath='{.data.password}' | base64 -d)"
export REDISCLI_AUTH=$pw
C="$VCLI -p $port"
run "$C ping"
say "Strings, counters and expiry: each command is a probe of the hash table in kv_probe"
run "$C set user:1000 Ada"
run "$C get user:1000"
run "$C incr visits"
run "$C incrby visits 41"
run "$C set session:42 token EX 3"
run "$C ttl session:42"
run "$C set user:1000 Grace NX"
run "$C set user:1000 Grace XX GET"
say "Redis Cluster hash slots come from the card's CRC16 block, hash tags included"
run "$C cluster keyslot somekey"
run "$C cluster keyslot '{user1000}.following'"
run "$C cluster keyslot '{user1000}.followers'"
say "Bulk writes, then SCAN with MATCH walks the card's slot table"
run "$C mset fruit:apple 1 fruit:pear 2 fruit:plum 3 veg:leek 4"
run "$C --scan --pattern 'fruit:*'"
run "$C dbsize"
say "Three seconds later the session key has expired; the engine reaps it on lookup"
sleep 2
run "$C get session:42"
run "$C ttl session:42"
say "Every command above, with its engine commands and RTL clocks, from the card log"
run "grep 'trace default/cache' $WORK/kvcard.log | tail -12"
say "Throughput with valkey-benchmark: the network path is software, every key operation is RTL"
run "$VBENCH -p $port -a $pw -t set,get,incr -n 20000 -r 10000 -P 16 -q"
say "INFO siliconetes: clocks per engine command, measured in the Verilated RTL"
run "$C info siliconetes | grep -E 'engine_(get|set|incr|scan|keyslot)|card_(live|probes)|cmdstat_card_(get|set|incr)'"
sleep "$P"
