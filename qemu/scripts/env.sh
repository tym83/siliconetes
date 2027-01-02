# Paths of the kube-silicon VM in the stand guest (override in the environment).
KS_ROOT=${KS_ROOT:-$HOME/qks}
KS_QEMU=${KS_QEMU:-$HOME/qemu-ks/src/build/qemu-system-riscv32}
KS_FW=${KS_FW:-$KS_ROOT/qemu/firmware/firmware.bin}
KS_BIN=${KS_BIN:-$KS_ROOT/bin}
KS_RUN=${KS_RUN:-/tmp/ks-run}
