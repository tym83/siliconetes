#!/usr/bin/env bash
# Signs the boot ROM firmware with the bundles into NVM images (fusing the OTP file on first use):
#   $KS_RUN/keys/image.nvm        release 1.0.0 (qemu/images/bundle.yaml), the image of bank A
#   $KS_RUN/keys/image-1.1.0.nvm  release 1.1.0 (qemu/images/bundle-1.1.0.yaml), staged into bank B
#   $KS_RUN/keys/tampered.nvm, tampered-1.1.0.nvm: one flipped bundle bit, old signature
set -euo pipefail
. "$(dirname "$0")/env.sh"
k=$KS_RUN/keys; mkdir -p "$k"
"$KS_BIN/ks-image" sign -firmware "$KS_FW" -bundle "$KS_ROOT/qemu/images/bundle.yaml" \
  -key "$k/machine.key" -otp "$k/machine.otp" -out "$k/image.nvm"
"$KS_BIN/ks-image" sign -firmware "$KS_FW" -bundle "$KS_ROOT/qemu/images/bundle-1.1.0.yaml" \
  -key "$k/machine.key" -otp "$k/machine.otp" -out "$k/image-1.1.0.nvm"
"$KS_BIN/ks-image" tamper -in "$k/image.nvm" -out "$k/tampered.nvm"
"$KS_BIN/ks-image" tamper -in "$k/image-1.1.0.nvm" -out "$k/tampered-1.1.0.nvm"
