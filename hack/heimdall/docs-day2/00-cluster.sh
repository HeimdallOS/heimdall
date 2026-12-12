#!/bin/bash
# Creates the 3 control plane + 1 worker cluster on $FROM_RELEASE, the release before $RELEASE.
source ~/day2/demo.sh
cd ~
run sudo --preserve-env=HOME talosctl cluster create dev --name ops --controlplanes 3 --workers 1 \
    --talos-version $FROM_RELEASE --kubernetes-version 1.37.1 \
    --vmlinuz-path img/$FROM_RELEASE/vmlinuz-amd64 --initrd-path img/$FROM_RELEASE/initramfs-amd64.xz \
    --install-image ghcr.io/heimdallos/installer:$FROM_RELEASE \
    --cni-bundle-url https://github.com/siderolabs/talos/releases/download/v1.14.8/talosctl-cni-bundle-amd64.tar.gz \
    --cpus 2 --memory 2560 --cpus-workers 2 --memory-workers 4096 --disk 8192 \
    --extra-disks 1 --extra-disks-size 2048 --disk-preallocate=false \
    --with-uefi=false --wait-timeout 15m
run sudo chown -R \$USER: ~/.talos ~/.kube
run kubectl get nodes -o wide
