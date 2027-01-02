#!/usr/bin/env bash
# Run a subset of PostgreSQL's regression tests (src/test/regress at REL_19_0)
# against a running siliconetes-pgcard and compare every statement's output
# with expected/*.out.
#   PGSRC=<postgres checkout at REL_19_0> hack/pg-demo/regress/regress.sh [host] [port] [outdir]
# Without PGSRC the script makes a shallow clone into $outdir/postgres.
set -uo pipefail
HERE=$(cd "$(dirname "$0")" && pwd)
H=${1:-127.0.0.1} P=${2:-5432} OUT=${3:-$HERE/../../../logs/pg/regress}
TESTS=${TESTS:-"boolean int2 int4 int8 text select insert update delete transactions"}
mkdir -p "$OUT/results"
if [ -z "${PGSRC:-}" ]; then
  PGSRC=$OUT/postgres
  [ -d "$PGSRC" ] || git clone -q --depth 1 --branch REL_19_0 https://github.com/postgres/postgres.git "$PGSRC"
fi
R=$PGSRC/src/test/regress
echo "postgres source: $(git -C "$PGSRC" describe --tags 2>/dev/null) $(git -C "$PGSRC" rev-parse HEAD)" >"$OUT/summary.txt"
echo "psql: $(psql --version)" >>"$OUT/summary.txt"
export PGTZ=UTC PGDATESTYLE="Postgres, MDY" PG_ABS_SRCDIR=$R PGAPPNAME=pg_regress
PSQL=(psql -X -h "$H" -p "$P" -U postgres)
"${PSQL[@]}" -d postgres -q -c "CREATE DATABASE regression" >/dev/null 2>&1 || true
python3 "$HERE/make-setup.py" "$R/sql/test_setup.sql" >"$OUT/setup.sql"
"${PSQL[@]}" -d regression -a -q <"$OUT/setup.sql" >"$OUT/results/setup.out" 2>&1
total_s=0 total_p=0 total_f=0 total_u=0
printf '%-14s %10s %8s %8s %12s\n' test statements passed failed unsupported >>"$OUT/summary.txt"
for t in $TESTS; do
  # pg_regress runs: psql -X -a -q -d regression < sql/T.sql > results/T.out 2>&1
  "${PSQL[@]}" -d regression -a -q -v HIDE_TABLEAM=on -v HIDE_TOAST_COMPRESSION=on \
    <"$R/sql/$t.sql" >"$OUT/results/$t.out" 2>&1
  diff -u "$R/expected/$t.out" "$OUT/results/$t.out" >"$OUT/results/$t.diff"
  python3 "$HERE/split.py" "$R/sql/$t.sql" "$R/expected/$t.out" "$OUT/results/$t.out" --json >"$OUT/results/$t.json"
  read -r s p f u < <(python3 -c 'import json,sys; d=json.load(open(sys.argv[1]))["summary"]; print(d["statements"], d["passed"], d["failed"], d["failed_unsupported_feature"])' "$OUT/results/$t.json")
  printf '%-14s %10d %8d %8d %12d\n' "$t" "$s" "$p" "$f" "$u" >>"$OUT/summary.txt"
  total_s=$((total_s+s)) total_p=$((total_p+p)) total_f=$((total_f+f)) total_u=$((total_u+u))
done
printf '%-14s %10d %8d %8d %12d\n' TOTAL $total_s $total_p $total_f $total_u >>"$OUT/summary.txt"
python3 "$HERE/classify.py" "$OUT/results" >"$OUT/failures.txt"
cat "$OUT/summary.txt"
