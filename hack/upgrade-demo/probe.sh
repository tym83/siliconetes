#!/usr/bin/env bash
# Availability probe: one API request every 100 ms through the load balancer, logs failures.
out=${1:-/tmp/upgrade-probe.log}
: > "$out"
while :; do
  t=$(date -u +%H:%M:%S.%N | cut -c1-12)
  if v=$(kubectl --context kind-upgrade --request-timeout=2s get --raw /version 2>&1); then
    echo "$t ok $(echo "$v" | grep -o '"gitVersion": *"[^"]*"' | cut -d'"' -f4)" >> "$out"
  else
    echo "$t FAIL $(echo "$v" | head -1)" >> "$out"
  fi
  sleep 0.1
done
