#!/bin/bash
# Creates the 3 control plane + 1 worker cluster "cfg" from the build of this run.
source ~/fixes/demo.sh
cd ~
run sudo --preserve-env=HOME talosctl cluster create dev --name cfg --controlplanes 3 --workers 1 \
    --talos-version ${FIX_TAG} \
    --vmlinuz-path img/fix/vmlinuz-amd64 --initrd-path img/fix/initramfs-amd64.xz \
    --install-image 10.5.0.1:5005/heimdallos/installer:${FIX_TAG} \
    --config-patch @fixes/registry.yaml \
    --cni-bundle-url https://github.com/siderolabs/talos/releases/download/v1.14.8/talosctl-cni-bundle-amd64.tar.gz \
    --cpus 2 --memory 2560 --cpus-workers 2 --memory-workers 4096 --disk 8192 \
    --disk-preallocate=false --with-uefi=false --wait-timeout 15m
run sudo chown -R \$USER: ~/.talos ~/.kube
run kubectl get nodes -o wide
