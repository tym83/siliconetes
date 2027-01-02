#!/bin/bash
# Signed boot scenarios of the emulated machine: the OTP holds an LMS public key, the NVM image
# carries an LMS signature of SHA-256(firmware || bundle), and the Verilated boot_ctrl (SIG=1)
# verifies it before the object store may replay. Usage: hack/boot-demo/run.sh [workdir]
set -u
ROOT=$(cd "$(dirname "$0")/../.." && pwd)
BIN=$ROOT/bin/siliconetes
W=${1:-$(mktemp -d)}
mkdir -p "$W"; cd "$W"
J=./nvm.journal
(cd "$ROOT" && go build -o "$W/smoke" ./hack/smoke && go build -o "$W/ectl" ./hack/ectl) || exit 1
date -u
boot() {  # boot <title> <args...>: power on, keep serving 2 s, then power off
  local title=$1; shift
  echo; echo "== $title"; echo "### siliconetes --journal $J $*"
  "$BIN" --journal "$J" --listen 127.0.0.1:23795 --debug-listen 127.0.0.1:23796 "$@" > out.log 2>&1 &
  local pid=$!
  for _ in $(seq 1 40); do grep -q "host interface on" out.log && break; kill -0 $pid 2>/dev/null || break; sleep 0.25; done
  if grep -q "host interface on" out.log; then
    if [ -f smoked ]; then  # later boots: the objects written by the first boot must have survived
      ./ectl 127.0.0.1:23795 /registry/pods/kube-system/ 2>&1 | head -6 | sed 's/^/ectl: /'
    else
      ./smoke 127.0.0.1:23795 2>&1 | tail -1 | sed 's/^/smoke: /'; touch smoked
    fi
    kill -TERM $pid; wait $pid
  else
    wait $pid; echo "exit code $?"
  fi
  grep -E "console:|boot:|store: replayed|level=(error|warning)" out.log | sed -E 's/^time="[^"]*" //'
}
cat > bundle.yaml <<'B'
apiVersion: siliconetes.dev/v1alpha1
kind: DesiredState
metadata: {name: machine}
spec: {kubernetes: v1.38.0, sources: []}
B
boot "1. first power-on: fuse the LMS public key, sign the image, empty object log" --bundle bundle.yaml
boot "2. power cycle: same image, the stored signature is reused, the object log replays" --bundle bundle.yaml
sed -i 's/v1.38.0/v1.38.1/' bundle.yaml
boot "3. bundle changed and not re-signed: the signature check fails" --bundle bundle.yaml --sign=false
boot "4. bundle changed and signed by the key holder: boots without touching the fuses" --bundle bundle.yaml
mv nvm.journal.key nvm.journal.key.vendor
sed -i 's/v1.38.1/v1.38.2/' bundle.yaml
boot "5. no signing key on the machine, bundle changed by whoever has NVM access" --bundle bundle.yaml
mv nvm.journal.key.vendor nvm.journal.key
sed -i 's/v1.38.2/v1.38.1/' bundle.yaml
boot "6. SRAM fault: BIST halts before anything is measured" --bundle bundle.yaml --sram-fault 100
echo; echo "== files"; ls -l nvm.journal.otp nvm.journal.key nvm.journal.sig 2>/dev/null; cat nvm.journal.otp
