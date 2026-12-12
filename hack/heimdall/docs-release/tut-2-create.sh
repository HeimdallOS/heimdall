# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
source ~/rel/lib.sh
cd ~/tut/heimdallos
run sudo --preserve-env=HOME talosctl cluster create dev --name first --controlplanes 1 --workers 1 \
    --vmlinuz-path vmlinuz-amd64 --initrd-path initramfs-amd64.xz \
    --install-image ghcr.io/heimdallos/installer:${RELEASE:?} \
    --config-patch @no-hosted-discovery.yaml \
    --with-uefi=false
