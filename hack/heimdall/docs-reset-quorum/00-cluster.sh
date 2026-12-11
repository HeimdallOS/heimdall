#!/bin/bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
#
# Creates a cluster of three control plane nodes and one worker on v1.15.0-dev.8.
source ~/rq/demo.sh
cd ~
run sudo --preserve-env=HOME talosctl cluster create dev --name rq --cidr 10.7.0.0/24 \
    --controlplanes 3 --workers 1 \
    --talos-version v1.15.0-dev.8 --kubernetes-version 1.37.1 \
    --vmlinuz-path img/vmlinuz-amd64 --initrd-path img/initramfs-amd64.xz \
    --install-image ghcr.io/heimdallos/installer:v1.15.0-dev.8 \
    --cni-bundle-url https://github.com/siderolabs/talos/releases/download/v1.14.8/talosctl-cni-bundle-amd64.tar.gz \
    --cpus 2 --memory 2560 --cpus-workers 2 --memory-workers 2048 --disk 8192 --disk-preallocate=false \
    --with-uefi=false --wait-timeout 15m
run sudo chown -R \$USER: ~/.talos ~/.kube
run kubectl get nodes
