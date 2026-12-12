#!/bin/bash
# Creates the 3 control plane + 1 worker cluster on v1.15.0-dev.8, the build before v1.15.0-heimdall.1.
source ~/day2/demo.sh
cd ~
run sudo --preserve-env=HOME talosctl cluster create dev --name ops --controlplanes 3 --workers 1 \
    --talos-version v1.15.0-dev.8 --kubernetes-version 1.37.1 \
    --vmlinuz-path img/v1.15.0-dev.8/vmlinuz-amd64 --initrd-path img/v1.15.0-dev.8/initramfs-amd64.xz \
    --install-image ghcr.io/heimdallos/installer:v1.15.0-dev.8 \
    --cni-bundle-url https://github.com/siderolabs/talos/releases/download/v1.14.8/talosctl-cni-bundle-amd64.tar.gz \
    --cpus 2 --memory 2560 --cpus-workers 2 --memory-workers 4096 --disk 8192 \
    --extra-disks 1 --extra-disks-size 2048 --disk-preallocate=false \
    --with-uefi=false --wait-timeout 15m
run sudo chown -R \$USER: ~/.talos ~/.kube
run kubectl get nodes -o wide
