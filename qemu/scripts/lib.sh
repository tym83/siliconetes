# Helpers of the milestone scripts (sourced).
# mark F: remember the current length of file F; since F: print what F got after the mark and move
# the mark (kept in F.mark, so it also works inside a pipeline, which runs in a subshell)
mark() { wc -l < "$1" > "$1.mark"; }
since() {
  local m n
  m=$(cat "$1.mark" 2>/dev/null || echo 0); n=$(wc -l < "$1")
  tail -n +$((m + 1)) "$1" | head -n $((n - m))
  echo "$n" > "$1.mark"
}
# wait_log F PATTERN [SECONDS]: wait until F has a line matching PATTERN after its mark
wait_log() {
  local f=$1 p=$2 t=${3:-60} i m
  m=$(cat "$f.mark" 2>/dev/null || echo 0)
  for i in $(seq $((t * 5))); do
    tail -n +$((m + 1)) "$f" | grep -qE "$p" && return 0
    sleep 0.2
  done
  echo "timeout waiting for '$p' in $f"; return 1
}
ctl() { curl -s --unix-socket "$KS_RUN/$1/boot-ctl.sock" -X "$2" ${4:+--data-binary @"$4"} "http://boot/$3"; }
# card_add <run> <id> <slot> <socket> / card_del <run> <id>: QMP device_add and device_del, transcript
# without the QMP greeting
card_add() {
  "$(dirname "${BASH_SOURCE[0]}")/qmp.py" "$KS_RUN/$1/qmp.sock" device_add \
    "{\"driver\":\"vfio-user-pci\",\"id\":\"$2\",\"bus\":\"ks-slot$3\",\"socket\":{\"path\":\"$4\",\"type\":\"unix\"}}" 2 | grep -v '"QMP"\|qmp_capabilities\|^<- {"return": {}}$' || true
}
card_del() {
  "$(dirname "${BASH_SOURCE[0]}")/qmp.py" "$KS_RUN/$1/qmp.sock" device_del "{\"id\":\"$2\"}" 6 | grep -v '"QMP"\|qmp_capabilities\|^<- {"return": {}}$' || true
}
wait_sock() { local i; for i in $(seq 100); do [ -S "$1" ] && return 0; sleep 0.1; done; echo "no socket $1"; return 1; }
# Network card helpers: the node's packet path of hack/netcard-demo/localtest.sh in a privileged
# container (four pod network namespaces wired like kindnet, echo servers); the card server runs
# inside it and serves the card on a socket in the run directory.
net_setup() { # net_setup <container> <rundir>
  docker run -d --rm --privileged --name "$1" -v "$2:$2" -v "$KS_BIN:/ks:ro" \
    -v "$KS_ROOT/hack/netcard-demo/localtest-state.json:/state.json:ro" --entrypoint sleep \
    "${NETCARD_IMAGE:-kindest/node:v1.38.0}" infinity >/dev/null
  docker exec -i "$1" bash -s <<'IN'
sysctl -qw net.ipv4.ip_forward=1
pod() { ip netns add "$1"; ip link add "v$1" type veth peer name eth0 netns "$1"
  ip link set "v$1" up; sysctl -qw "net.ipv4.conf.v$1.proxy_arp=1"
  ip -n "$1" link set lo up; ip -n "$1" link set eth0 up
  ip -n "$1" addr add "$2/32" dev eth0; ip -n "$1" route add default dev eth0; ip route add "$2/32" dev "v$1"; }
pod server 10.244.1.5; pod server2 10.244.1.8; pod client 10.244.1.6; pod intruder 10.244.2.7
(ip netns exec server /ks/netcard-echo server 8080 &) ; (ip netns exec server2 /ks/netcard-echo server2 8080 &)
IN
}
net_card_start() { # net_card_start <container> <rundir>: the card server, waiting for device_add on <rundir>/net0.sock
  docker exec -d "$1" sh -c "/ks/ks-vfu-net -socket $2/net0.sock -stop '/ks/siliconetes-netcard nft-off' -- /ks/siliconetes-netcard run --node local --state /state.json --log-dir /tmp/nc > $2/net.log 2>&1"
  wait_sock "$2/net0.sock" && docker exec "$1" chmod 666 "$2/net0.sock"
}
net_try() { # net_try <container> POD URL EXPECT: prints PASS/FAIL, returns 0 if as expected
  local out rc got r
  out=$(docker exec "$1" ip netns exec "$2" curl -s -m 2 "$3" 2>&1); rc=$?
  got=fail; [ $rc -eq 0 ] && got=ok
  r=PASS; [ "$got" = "$4" ] || r=FAIL
  printf '%s  %-9s -> %-22s expected %-4s got %-4s %s\n' "$r" "$2" "$3" "$4" "$got" "$out"
  [ $r = PASS ]
}
