# Shared settings of the Valkey card demo. Override in the environment.
ROOT=${ROOT:-$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)}
WORK=${WORK:-$HOME/kvcard-demo}
KUBECONFIG_DEMO=${KUBECONFIG_DEMO:-$HOME/.kube/config}
KCTX=${KCTX:-kind-silicon}
# valkey-cli and valkey-benchmark, or the redis-* tools of the same protocol
VCLI=${VCLI:-$(command -v valkey-cli || command -v redis-cli || echo valkey-cli)}
VBENCH=${VBENCH:-$(command -v valkey-benchmark || command -v redis-benchmark || echo valkey-benchmark)}
k() { kubectl --kubeconfig "$KUBECONFIG_DEMO" --context "$KCTX" "$@"; }
build_kvcard() {
  nice make -C "$ROOT/emu/kvcard" -j2
  (cd "$ROOT/cmd/siliconetes-kvcard" && GOFLAGS="-mod=mod -p=2" nice go build -o "$ROOT/bin/siliconetes-kvcard" .)
}
