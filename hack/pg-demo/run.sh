#!/usr/bin/env bash
# Stand guest: the PostgreSQL card demo (recorded by record.sh). Expects install.sh.
# A Postgres object becomes a database on the card, psql connects with the
# credentials the card wrote into a Secret, and two sessions show MVCC while
# every scan reports its cycles on the Verilated scan_filter and mvcc_vis.
set -uo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
. "$here/env.sh"
P=${PAUSE:-2}
say() { printf '\n\033[1;36m# %s\033[0m\n' "$*"; sleep "$P"; }
run() { printf '\033[1;32m$\033[0m %s\n' "$*"; eval "$@"; sleep 1; }

say "Kubernetes computer: a PostgreSQL expansion card whose scans run on Verilated RTL"
run "k get crd postgreses.siliconetes.dev"
say "A Postgres object with the fields of Cozystack's Postgres application"
run "cat $here/manifests/example-postgres.yaml"
run "k apply -f $here/manifests/example-postgres.yaml"
k wait --for=jsonpath='{.status.phase}'=Ready postgres/shop --timeout=60s >/dev/null
say "The card created an instance with database orders and users app and analyst"
run "k get postgres shop"
run "k get postgres shop -o jsonpath='{.status.message}{\"\\n\"}'"
run "grep 'default/shop' $WORK/pgcard.log | tail -2"
port=$(k get postgres shop -o jsonpath='{.status.port}')
pw_app=$(k get secret shop-credentials -o jsonpath='{.data.app}' | base64 -d)
pw_ro=$(k get secret shop-credentials -o jsonpath='{.data.analyst}' | base64 -d)
say "psql connects as app with the password from Secret shop-credentials"
printf '\033[1;32m$\033[0m %s\n' "export PGPASSWORD=\$(k get secret shop-credentials -o jsonpath='{.data.app}' | base64 -d)"
export PGPASSWORD=$pw_app
run "psql -h 127.0.0.1 -p $port -U app -d orders -c 'SELECT version()'"
run "psql -h 127.0.0.1 -p $port -U app -d orders -c 'CREATE TABLE orders (id serial, amount int8, customer text)' -c \"INSERT INTO orders (amount, customer) SELECT g * 7 % 1000, 'c' || g FROM generate_series(1, 2000) g\" -c '\\dt'"
say "A scan with a predicate: the card checks visibility and id/amount in hardware, one page at a time"
run "psql -h 127.0.0.1 -p $port -U app -d orders -c 'SET siliconetes.scan_notice = on' -c 'SELECT count(*), sum(amount) FROM orders WHERE amount >= 500 AND id > 100'"
say "The read-only user analyst may read but not write"
PGPASSWORD=$pw_ro run "psql -h 127.0.0.1 -p $port -U analyst -d orders -c 'SELECT count(*) FROM orders' -c 'DELETE FROM orders'"
say "MVCC with two sessions: B keeps seeing the old row until A commits"
STEP=1.5 "$here/mvcc-demo.sh" 127.0.0.1 "$port" app orders
say "Every xl_crc of the WAL came from the card's crc32c block"
run "$ROOT/bin/siliconetes-pgcard walverify $WORK/data/default_shop/pg_wal/000000010000000000000001"
sleep "$P"
