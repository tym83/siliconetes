# Shared settings of the network card scripts (sourced). Runs in the stand guest.
CLUSTER=${CLUSTER:-silicon}
NODES=${NODES:-"silicon-control-plane silicon-worker silicon-worker2"}
NC_BIN=${NC_BIN:-$HOME/siliconetes-netcard}
WORK=${WORK:-$HOME/netcard-demo}
SERVER=${SERVER:-https://silicon-control-plane:6443}
LB=${LB:-card}
POD_CIDR=${POD_CIDR:-10.244.0.0/16}
SVC_CIDR=${SVC_CIDR:-10.96.0.0/16}
k() { kubectl --context "${KCTX:-kind-$CLUSTER}" "$@"; }
# card NODE ARGS...: run the card CLI inside a node container
card() { local n=$1; shift; docker exec "$n" siliconetes-netcard "$@"; }
card_start() { # card_start NODE [extra run flags]
  local n=$1; shift
  docker exec -d "$n" sh -c "mkdir -p /var/log/siliconetes-netcard && exec siliconetes-netcard run --node $n \
    --server $SERVER --token-file /etc/siliconetes-netcard/token --lb $LB --pod-cidr $POD_CIDR --svc-cidr $SVC_CIDR $* \
    >> /var/log/siliconetes-netcard/firmware.log 2>&1"
}
card_stop() { docker exec "$1" pkill -f "siliconetes-netcard run" || true; }
card_wait() { # card_wait NODE: until the control socket answers
  for _ in $(seq 60); do card "$1" stat --flows 0 >/dev/null 2>&1 && return 0; sleep 1; done
  echo "card on $1 did not come up"; docker exec "$1" tail -20 /var/log/siliconetes-netcard/firmware.log; return 1
}
