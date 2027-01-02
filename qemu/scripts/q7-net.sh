#!/usr/bin/env bash
# The cluster network card as a hot-plug device of the kube-silicon VM. The node's packet path is
# the one of the existing local datapath test (hack/netcard-demo/localtest.sh): a privileged
# container with four pod network namespaces wired like kindnet, echo servers and curl. The card
# server (ks-vfu-net) runs inside that container and serves the card on a socket in the run
# directory; QMP device_add inserts it into slot 0, the server runs the RTL self-test on the
# Verilated pipeline and starts the card firmware, which installs its nftables hooks and decides
# every new connection (NetworkPolicy verdicts, Service backends). device_del stops the firmware
# and takes the hooks out of the packet path.
set -uo pipefail
. "$(dirname "$0")/env.sh"
. "$(dirname "$0")/lib.sh"
S=$(dirname "$0")
d=$KS_RUN/q7-net
date -u
"$S/keys.sh" >/dev/null
rm -rf "$d"; mkdir -p "$d"
echo "== power-on"
"$S/vm.sh" q7-net --keep
mark "$d/serial.log"
ctr=ks-q7-net
docker rm -f $ctr >/dev/null 2>&1
net_setup $ctr "$d"
trap 'docker kill $ctr >/dev/null 2>&1 || true' EXIT
try() { net_try $ctr "$@" || echo FAIL >> "$d/failed"; }
echo
echo "== without the card: no policy is enforced and the Service address does not answer"
try intruder http://10.244.1.5:8080/ ok
try client   http://10.96.5.5/ fail
net_card_start $ctr "$d"
echo
echo "== QMP device_add: network card into slot 0"
card_add q7-net net0 0 "$d/net0.sock"
wait_log "$d/serial.log" "card event: card ready" 30
since "$d/serial.log"
echo "== card server: RTL self-test at insertion"
grep -E "insertion|firmware started|state" "$d/net.log"
echo
echo "== with the card (default-deny in namespace demo, allow app=client -> app=server on port http)"
try client   http://10.244.1.5:8080/ ok
try client   http://10.96.5.5/ ok
try client   http://10.96.5.5/ ok
try intruder http://10.244.1.5:8080/ fail
try intruder http://10.96.5.5/ fail
try server   http://10.244.1.6:8080/ fail
try server   http://10.96.5.5/ ok
echo "-- hairpin: server reaches itself through Service demo/solo"
try server   http://10.96.5.9/ ok
echo "-- conntrack: the DNAT of the Service connections follows the card's choice"
docker exec $ctr sh -c "conntrack -L -d 10.96.5.5 2>/dev/null | head -4"
docker exec $ctr /ks/siliconetes-netcard stat --flows 8
echo
echo "== QMP device_del: the card leaves slot 0"
card_del q7-net net0
sleep 1
since "$d/serial.log"
grep -E "stopped|removal|removed" "$d/net.log" | tail -3
echo "== without the card again: hooks gone, no policy, no Service address"
try intruder http://10.244.1.5:8080/ ok
try client   http://10.96.5.5/ fail
echo
echo "== insert the card again, into slot 3"
card_add q7-net net1 3 "$d/net0.sock"
wait_log "$d/serial.log" "card event: card ready" 30
since "$d/serial.log" | grep "slot 3"
try client   http://10.96.5.5/ ok
try intruder http://10.96.5.5/ fail
card_del q7-net net1
sleep 1
echo "== card firmware log"
grep -v ' -> ' "$d/net.log" | grep -v "^ks-vfu-net" | head -20
[ -f "$d/failed" ] && echo "RESULT: FAIL" || echo "RESULT: PASS"
"$S/vm-stop.sh" q7-net
