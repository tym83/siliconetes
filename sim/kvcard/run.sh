#!/bin/sh
# Runs the Valkey card block testbenches (crc16_slot, kv_probe); prints PASS only if all pass.
cd "$(dirname "$0")"
export PYTHONDONTWRITEBYTECODE=1
ok=1
for b in crc16_slot kv_probe; do
  out=$(cd "$b" && sh run.sh 2>&1) || ok=0
  echo "$out" | grep -E "PASS|FAIL" | sed "s/^/$b: /"
  echo "$out" | grep -q "PASS" || ok=0
  echo "$out" | grep -q "FAIL" && ok=0
done
[ $ok = 1 ] && echo PASS || { echo FAIL; exit 1; }
