#!/usr/bin/env bash
# Signs the boot ROM firmware and the bundle into $KS_RUN/keys/image.nvm (fusing the OTP file on
# first use) and derives a tampered copy with one flipped bundle bit.
set -euo pipefail
. "$(dirname "$0")/env.sh"
k=$KS_RUN/keys; mkdir -p "$k"
"$KS_BIN/ks-image" sign -firmware "$KS_FW" -bundle "$KS_ROOT/qemu/images/bundle.yaml" \
  -key "$k/machine.key" -otp "$k/machine.otp" -out "$k/image.nvm"
"$KS_BIN/ks-image" tamper -in "$k/image.nvm" -out "$k/tampered.nvm"
