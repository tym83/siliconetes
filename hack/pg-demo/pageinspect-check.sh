#!/usr/bin/env bash
# Checks that the card writes real PostgreSQL heap pages: the same statements
# run on the card and on PostgreSQL 19, and pageinspect of PostgreSQL 19
# decodes both pages.
#   hack/pg-demo/pageinspect-check.sh CARD_HOST CARD_PORT PG_PSQL...
# PG_PSQL is the command that runs psql of the reference server, e.g.
#   kubectl --context admin@workshop -n tenant-silicon exec -i pgcard-pg19-ref -- psql -U postgres
set -euo pipefail
H=$1 P=$2; shift 2
SQL="CREATE TABLE pi (a int4, b int8, c text, d bool, e int2);
INSERT INTO pi VALUES (1, 10000000000, 'hello', true, 7), (2, NULL, 'a somewhat longer text value', false, NULL), (3, -5, NULL, NULL, -1);
UPDATE pi SET c = 'updated' WHERE a = 1;
DELETE FROM pi WHERE a = 3;
SELECT count(*) FROM pi;"
card() { psql -X -h "$H" -p "$P" -U postgres -d postgres "$@"; }
echo "== statements, run on the card ($H:$P) and on the reference server"
echo "$SQL"
card -q -c "DROP TABLE IF EXISTS pi" >/dev/null
echo "$SQL" | card -q -At
HEX=$(card -At -c "SELECT card_page_hex('pi', 0)")
ITEMS="lp, lp_off, lp_flags, lp_len, t_xmin, t_xmax, t_field3, t_ctid, t_infomask2, t_infomask, t_hoff, t_bits"
"$@" -X -q -d postgres <<EOF
\\pset footer off
SELECT version();
DROP TABLE IF EXISTS pi, cardpage;
CREATE EXTENSION IF NOT EXISTS pageinspect;
\\echo == page written by the card, decoded by pageinspect
CREATE TEMP TABLE cardpage AS SELECT decode('$HEX', 'hex') AS p;
SELECT length(p) AS bytes, (page_header(p)).* FROM cardpage;
SELECT $ITEMS FROM cardpage, heap_page_items(p);
$SQL
SELECT lp, tuple_data_split('pi'::regclass, t_data, t_infomask, t_infomask2, t_bits) AS card_attrs FROM cardpage, heap_page_items(p);
\\echo == page written by PostgreSQL for the same statements
SELECT 8192 AS bytes, (page_header(get_raw_page('pi', 0))).*;
SELECT $ITEMS FROM heap_page_items(get_raw_page('pi', 0));
SELECT lp, tuple_data_split('pi'::regclass, t_data, t_infomask, t_infomask2, t_bits) AS pg_attrs FROM heap_page_items(get_raw_page('pi', 0));
\\echo == items that differ in anything but xids and the page LSN
SELECT c.lp, c.lp_off, c.lp_len, c.t_infomask2, c.t_infomask, c.t_ctid, c.t_bits, c.t_data AS card_data,
       r.lp_off, r.lp_len, r.t_infomask2, r.t_infomask, r.t_ctid, r.t_bits, r.t_data AS pg_data
FROM (SELECT h.* FROM cardpage, heap_page_items(p) h) c
FULL JOIN heap_page_items(get_raw_page('pi', 0)) r USING (lp)
WHERE (c.lp_off, c.lp_flags, c.lp_len, c.t_infomask2, c.t_infomask, c.t_hoff, c.t_ctid, coalesce(c.t_bits, ''), c.t_data)
  IS DISTINCT FROM (r.lp_off, r.lp_flags, r.lp_len, r.t_infomask2, r.t_infomask, r.t_hoff, r.t_ctid, coalesce(r.t_bits, ''), r.t_data);
SELECT count(*) AS differing_items FROM (SELECT h.* FROM cardpage, heap_page_items(p) h) c
FULL JOIN heap_page_items(get_raw_page('pi', 0)) r USING (lp)
WHERE (c.lp_off, c.lp_flags, c.lp_len, c.t_infomask2, c.t_infomask, c.t_hoff, c.t_ctid, coalesce(c.t_bits, ''), c.t_data)
  IS DISTINCT FROM (r.lp_off, r.lp_flags, r.lp_len, r.t_infomask2, r.t_infomask, r.t_hoff, r.t_ctid, coalesce(r.t_bits, ''), r.t_data);
SELECT a.lower = b.lower AND a.upper = b.upper AND a.special = b.special AND a.pagesize = b.pagesize
       AND a.version = b.version AS page_headers_match
FROM cardpage, page_header(p) a, page_header(get_raw_page('pi', 0)) b;
EOF
