# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
source ~/rel/lib.sh
cd ~/mig
run talosctl version --client --short
run sudo --preserve-env=HOME talosctl cluster create dev --name mig --controlplanes 3 --workers 1 --with-kubespan \
    --disk 10240 --with-uefi=false \
    --vmlinuz-path ~/dl/talos-v1.14.8/vmlinuz-amd64 --initrd-path ~/dl/talos-v1.14.8/initramfs-amd64.xz
run sudo chown -R \$USER: ~/.talos ~/.kube
run talosctl -n 10.5.0.2 get members
run kubectl get nodes -o wide
run talosctl -n 10.5.0.5 get kubespanpeerstatuses
