# Shared settings of the PostgreSQL card demo. Override in the environment.
ROOT=${ROOT:-$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)}
WORK=${WORK:-$HOME/pgcard-demo}
KUBECONFIG_DEMO=${KUBECONFIG_DEMO:-$HOME/.kube/config}
KCTX=${KCTX:-kind-silicon}
k() { kubectl --kubeconfig "$KUBECONFIG_DEMO" --context "$KCTX" "$@"; }
