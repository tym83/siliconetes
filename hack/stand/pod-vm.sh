#!/usr/bin/env bash
# Runs inside the unprivileged stand pod (tenant-silicon/silicon-stand, /dev/kvm from the KubeVirt
# device plugin): boots an Ubuntu guest with QEMU/KVM that hosts docker, kind and the emulator.
set -euo pipefail
W=/work
mkdir -p $W/vm && cd $W/vm
if ! command -v qemu-system-x86_64 >/dev/null; then
  apt-get update -qq && DEBIAN_FRONTEND=noninteractive apt-get install -y -qq qemu-system-x86 qemu-utils \
    cloud-image-utils wget openssh-client rsync curl >/dev/null
fi
[ -f noble.img ] || wget -q -O noble.img https://cloud-images.ubuntu.com/noble/current/noble-server-cloudimg-amd64.img
[ -f disk.qcow2 ] || { qemu-img create -q -f qcow2 -F qcow2 -b noble.img disk.qcow2 44G; }
[ -f id_ed25519 ] || ssh-keygen -q -t ed25519 -N '' -f id_ed25519
cat > user-data <<UD
#cloud-config
hostname: silicon-stand
users:
  - name: tim
    shell: /bin/bash
    sudo: ALL=(ALL) NOPASSWD:ALL
    ssh_authorized_keys: ["$(cat id_ed25519.pub)"]
package_update: true
packages: [git, tmux, curl, jq, build-essential, python3, ca-certificates, docker.io, asciinema, verilator, rsync]
runcmd:
  - usermod -aG docker tim && systemctl enable --now docker
  - curl -fsSL -o /usr/local/bin/kubectl "https://dl.k8s.io/release/\$(curl -fsSL https://dl.k8s.io/release/stable.txt)/bin/linux/amd64/kubectl" && chmod +x /usr/local/bin/kubectl
  - curl -fsSL -o /usr/local/bin/kind https://kind.sigs.k8s.io/dl/latest/linux-amd64 && chmod +x /usr/local/bin/kind
  - curl -fsSL https://go.dev/dl/go1.25.5.linux-amd64.tar.gz | tar -C /usr/local -xz
  - sysctl -w fs.inotify.max_user_watches=1048576 fs.inotify.max_user_instances=8192
  - touch /var/lib/stand-ready
UD
[ -f seed.img ] || cloud-localds seed.img user-data
if ! pgrep -f qemu-system-x86_64 >/dev/null; then
  nohup qemu-system-x86_64 -enable-kvm -cpu host -smp 12 -m 14G -nographic \
    -drive file=disk.qcow2,if=virtio -drive file=seed.img,if=virtio,format=raw \
    -netdev user,id=n0,hostfwd=tcp:127.0.0.1:2222-:22,hostfwd=tcp:127.0.0.1:8080-:8080 \
    -device virtio-net-pci,netdev=n0 > qemu.log 2>&1 &
fi
echo "guest booting; ssh -i $W/vm/id_ed25519 -p 2222 tim@127.0.0.1"
