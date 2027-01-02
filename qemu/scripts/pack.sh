#!/usr/bin/env bash
# Packs the kube-silicon VM runtime (QEMU fork binary, firmware, unit servers, scripts) into
# $KS_RUN/ks-vm.tgz for a host that has no build tools, such as the KubeVirt VM.
set -euo pipefail
. "$(dirname "$0")/env.sh"
s=$(mktemp -d)
mkdir -p "$s/ks/bin" "$s/ks/qemu/firmware"
cp "$KS_QEMU" "$s/ks/qemu-system-riscv32"
git -C "$(dirname "$KS_QEMU")/.." rev-parse HEAD > "$s/ks/QEMU_COMMIT"
cp "$KS_BIN"/ks-image "$KS_BIN"/ks-vfu-* "$KS_BIN"/siliconetes-* "$KS_BIN"/netcard-echo "$KS_BIN"/smoke "$KS_BIN"/ectl "$s/ks/bin/"
cp "$KS_ROOT"/qemu/firmware/firmware.bin "$KS_ROOT"/qemu/firmware/firmware.elf "$s/ks/qemu/firmware/"
cp -r "$KS_ROOT/qemu/images" "$KS_ROOT/qemu/scripts" "$s/ks/qemu/"
mkdir -p "$KS_RUN"
tar -C "$s" -czf "$KS_RUN/ks-vm.tgz" ks
ls -l "$KS_RUN/ks-vm.tgz"
