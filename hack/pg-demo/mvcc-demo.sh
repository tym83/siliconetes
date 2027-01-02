#!/usr/bin/env bash
# MVCC on the card with two psql sessions.
# Session A updates a row inside a transaction; session B keeps reading the old
# row version until A commits. Every SELECT goes through the Verilated
# scan_filter + mvcc_vis, and the card prints its cycle counts as NOTICEs.
#   hack/pg-demo/mvcc-demo.sh [host] [port] [user] [database]
# PGPASSWORD is passed through to psql.
set -euo pipefail
H=${1:-127.0.0.1} P=${2:-5432} U=${3:-postgres} D=${4:-postgres}
PSQL=(psql -X -q -a -h "$H" -p "$P" -U "$U" -d "$D" -v ON_ERROR_STOP=0)
pause() { sleep "${STEP:-0.6}"; }
exec 3> >("${PSQL[@]}" 2>&1 | sed -u 's/^/[A] /')
exec 4> >("${PSQL[@]}" 2>&1 | sed -u 's/^/                                        [B] /')
a() { echo "$1" >&3; pause; }
b() { echo "$1" >&4; pause; }

a "DROP TABLE IF EXISTS accounts;"
a "CREATE TABLE accounts (id int4, balance int8, owner text);"
a "INSERT INTO accounts VALUES (1, 100, 'alice'), (2, 50, 'bob');"
a "SET siliconetes.scan_notice = on;"
b "SET siliconetes.scan_notice = on;"
b "SELECT * FROM accounts WHERE id = 1;"
a "BEGIN;"
a "UPDATE accounts SET balance = balance + 900 WHERE id = 1;"
a "SELECT * FROM accounts WHERE id = 1;"
b "SELECT * FROM accounts WHERE id = 1;"
a "COMMIT;"
b "SELECT * FROM accounts WHERE id = 1;"
b "SHOW siliconetes.card_stats;"
exec 3>&- 4>&-
sleep 1
