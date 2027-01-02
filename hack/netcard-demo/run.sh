#!/usr/bin/env bash
# Stand guest: the network card demo (recorded by record.sh). Expects install.sh and setup.sh.
set -uo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
. "$here/env.sh"
P=${PAUSE:-2}
say() { printf '\n\033[1;36m# %s\033[0m\n' "$*"; sleep "$P"; }
run() { printf '\033[1;32m$\033[0m %s\n' "$*"; eval "$@"; sleep 1; }
probe() { # probe NS: frontend in NS fetches http://web.shop/hostname through the Service
  printf '\033[1;32m$\033[0m kubectl -n %s exec frontend -- wget -qO- -T 3 http://web.shop/hostname\n' "$1"
  if out=$(k -n "$1" exec frontend -- wget -qO- -T 3 http://web.shop/hostname 2>&1); then
    printf '  \033[1;32mconnected\033[0m: answered by pod %s\n' "$out"
  else
    printf '  \033[1;31mno connection\033[0m: %s\n' "$(echo "$out" | head -1)"
  fi
}
webnode=$(k -n shop get pod web -o jsonpath='{.spec.nodeName}')
flows() { docker exec "$webnode" sh -c "tail -n $1 /var/log/siliconetes-netcard/flows.jsonl" |
  jq -r '"  \(.source.name // .source.ip) (ID \(.source.identity)) -> \(.destination.name // .destination.ip):\(.destination.port) (ID \(.destination.identity))\(if .service then " via " + .service else "" end)  \(.verdict) \(.drop_reason // "")"'; }

say "Kubernetes computer: the cluster network card (Verilated RTL) enforces NetworkPolicy on a live kind cluster"
run "k get nodes"
say "Every node runs the card firmware; nftables sends the first packet of each new pod connection to the card"
run "docker exec $webnode nft list chain ip siliconetes-netcard card_pre | sed -n '2,8p'"
run "k get pods -A -o wide -l 'app in (web,frontend)'"
say "No policies yet: both frontends reach the web server through its Service"
probe shop; probe guest
say "Default deny for namespace shop"
run "k apply -f $here/policies.yaml"; sleep 2
probe shop; probe guest
say "Allow HTTP to the web server from frontends of namespace shop"
run "cat $here/allow.yaml | sed -n '/^spec/,\$p'"
run "k apply -f $here/allow.yaml"; sleep 2
probe shop; probe guest
say "Flow log of the card on $webnode (records from the RTL flow-log FIFO, decorated with pod names)"
flows 6
say "Counters read from the card's counter port: verdicts and per-rule hits"
run "docker exec $webnode siliconetes-netcard stat --flows 0"
say "Now stop the card firmware on every node: the card is off, its queue hooks stay in place"
for n in $NODES; do card_stop "$n"; done
sleep 1
run "docker exec $webnode pgrep -fa 'siliconetes-netcard run' || echo 'no card firmware running'"
probe shop
say "Without the card no new pod connection is admitted (fail-closed): even the allowed frontend and DNS fail"
say "Power the card back on: it reprograms its tables from the API and traffic flows again"
for n in $NODES; do card_start "$n" --quiet; done
for n in $NODES; do card_wait "$n" >/dev/null; done
probe shop; probe guest
say "The verdicts came from the RTL pipeline: 6 clocks per header, one header per clock"
run "docker exec $webnode siliconetes-netcard stat --flows 3 | sed -n '1,3p;/recent/,\$p'"
