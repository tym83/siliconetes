# Shared settings of the GPU demo (sourced). Runs in the stand guest.
CLUSTER=${CLUSTER:-silicon}
NODE=${NODE:-silicon-worker}
NS=${NS:-gpu-demo}
DEVD_BIN=${DEVD_BIN:-$HOME/siliconetes-devd}
WORK=${WORK:-$HOME/gpu-demo}
IMAGE=${IMAGE:-busybox:1.37}
k() { kubectl --kubeconfig "$WORK/kubeconfig" "$@"; }
card() { docker exec "$NODE" siliconetes-devd ctl "$@"; }
