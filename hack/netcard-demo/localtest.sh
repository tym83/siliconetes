#!/usr/bin/env bash
# Local datapath test of the network card without a cluster: one privileged container (the kind
# node image, for nft, iproute2, conntrack and curl) with four pod network namespaces wired like
# kindnet (veth, /32 routes), the card firmware in offline mode (--state), and curl between pods.
# Checks: NetworkPolicy verdicts on real packets, the card's own Service DNAT, hairpin, the
# fail-closed behaviour when the firmware stops, and recovery after restart.
#   hack/netcard-demo/localtest.sh [IMAGE]
set -euo pipefail
root="$(cd "$(dirname "$0")/../.." && pwd)"
img=${1:-kindest/node@sha256:a1ed56cfb0e7b93589bdf97c8cd566405a265939e3620fc4f5de89adff580ae5}
name=netcard-localtest-$$
docker run -d --rm --privileged --name "$name" --entrypoint sleep "$img" infinity >/dev/null
trap 'docker kill "$name" >/dev/null 2>&1 || true' EXIT
docker cp "$root/bin/siliconetes-netcard" "$name:/usr/local/bin/"
docker cp "$root/bin/netcard-echo" "$name:/usr/local/bin/"
docker cp "$root/hack/netcard-demo/localtest-state.json" "$name:/state.json"
docker exec -i "$name" bash -s <<'IN'
set -u
sysctl -qw net.ipv4.ip_forward=1
pod() { # pod NAME IP
  ip netns add "$1"; ip link add "v$1" type veth peer name eth0 netns "$1"
  ip link set "v$1" up; sysctl -qw "net.ipv4.conf.v$1.proxy_arp=1"
  ip -n "$1" link set lo up; ip -n "$1" link set eth0 up
  ip -n "$1" addr add "$2/32" dev eth0; ip -n "$1" route add default dev eth0
  ip route add "$2/32" dev "v$1"
}
pod server 10.244.1.5; pod server2 10.244.1.8; pod client 10.244.1.6; pod intruder 10.244.2.7
ip netns exec server netcard-echo server 8080 & ip netns exec server2 netcard-echo server2 8080 &
sleep 0.5
try() { # try POD URL EXPECT
  out=$(ip netns exec "$1" curl -s -m 2 "$2" 2>&1); rc=$?
  got=fail; [ $rc -eq 0 ] && got=ok
  res=PASS; [ "$got" = "$3" ] || res=FAIL
  printf '%s  %-9s -> %-22s expected %-4s got %-4s %s\n' "$res" "$1" "$2" "$3" "$got" "$out"
  [ "$res" = PASS ] || echo FAILED >> /tmp/failed
}
echo "== without the card (no nftables hooks): everything connects"
try intruder http://10.244.1.5:8080/ ok
echo "== card on (offline state: default-deny in demo, allow app=client -> app=server on port http)"
siliconetes-netcard run --node local --state /state.json --log-dir /tmp/nc > /tmp/nc.log 2>&1 &
sleep 2
try client   http://10.244.1.5:8080/ ok
try client   http://10.96.5.5/ ok
try client   http://10.96.5.5/ ok
try intruder http://10.244.1.5:8080/ fail
try intruder http://10.96.5.5/ fail
try server   http://10.244.1.6:8080/ fail
try server   http://10.96.5.5/ ok
echo "== hairpin: server reaches itself through Service demo/solo (only backend: server)"
try server   http://10.96.5.9/ ok
echo "== conntrack: the DNAT of the Service connections was done by the card's choice"
conntrack -L -d 10.96.5.5 2>/dev/null | head -5
siliconetes-netcard stat --flows 12
echo "== firmware stopped: hooks stay, new connections are dropped (fail-closed)"
pkill -f 'siliconetes-netcard run'; sleep 1
try client   http://10.244.1.5:8080/ fail
echo "== firmware restarted"
siliconetes-netcard run --node local --state /state.json --log-dir /tmp/nc >> /tmp/nc.log 2>&1 &
sleep 2
try client   http://10.96.5.5/ ok
try intruder http://10.96.5.5/ fail
pkill -f 'siliconetes-netcard run'; sleep 1
echo "== validate mode: a kube-proxy-like DNAT rule picks the backend at random; the card's choice is logged next to it"
iptables -t nat -A PREROUTING -d 10.96.5.5 -p tcp --dport 80 -m statistic --mode random --probability 0.5 -j DNAT --to-destination 10.244.1.5:8080
iptables -t nat -A PREROUTING -d 10.96.5.5 -p tcp --dport 80 -j DNAT --to-destination 10.244.1.8:8080
siliconetes-netcard run --node local --state /state.json --log-dir /tmp/nc --lb validate >> /tmp/nc.log 2>&1 &
sleep 2
for i in 1 2 3 4 5 6 7 8; do try client http://10.96.5.5/ ok; done
try intruder http://10.96.5.5/ fail
siliconetes-netcard stat --flows 4
echo "== firmware log"
grep -v ' -> ' /tmp/nc.log
pkill -f 'siliconetes-netcard run'; sleep 1; siliconetes-netcard nft-off
[ -f /tmp/failed ] && { echo "RESULT: FAIL"; exit 1; } || echo "RESULT: PASS"
IN
