#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
set -euo pipefail
work="$(realpath "${1:?asset directory is required}")"
mkdir -p "${work}/upstream" "${work}/assets" "${work}/bin"

fetch() {
  curl --fail --location --retry 3 --connect-timeout 20 --max-time 600 "$1" -o "$2"
}

upstream=https://github.com/siderolabs/talos/releases/download/v1.15.0-rc.0
for asset in talosctl-linux-amd64 talosctl-cni-bundle-amd64.tar.gz sha256sum.txt; do
  fetch "${upstream}/${asset}" "${work}/upstream/${asset}"
done
(cd "${work}/upstream" && sha256sum --check --ignore-missing sha256sum.txt)
cp "${work}/upstream/talosctl-linux-amd64" "${work}/bin/upstream-talosctl"
cp "${work}/upstream/talosctl-cni-bundle-amd64.tar.gz" "${work}/assets/"

release=https://github.com/HeimdallOS/heimdall/releases/download/v1.15.0-heimdall.1
for asset in vmlinuz-amd64 initramfs-amd64.xz sha256sum.txt; do
  fetch "${release}/${asset}" "${work}/assets/${asset}"
done
(cd "${work}/assets" && sha256sum --check --ignore-missing sha256sum.txt)

fetch https://dl.k8s.io/release/v1.38.0-rc.0/bin/linux/amd64/kubectl "${work}/bin/kubectl"
fetch https://dl.k8s.io/release/v1.38.0-rc.0/bin/linux/amd64/kubectl.sha256 "${work}/kubectl.sha256"
printf '%s  %s\n' "$(cat "${work}/kubectl.sha256")" "${work}/bin/kubectl" | sha256sum --check -
chmod 0755 "${work}/bin/kubectl" "${work}/bin/upstream-talosctl"

fetch https://files.pythonhosted.org/packages/55/72/d79812aa210d411f7659fde4bbb1d5ef0e80950ff70f98bfdc57e12787dc/asciinema-2.4.0-py3-none-any.whl "${work}/asciinema.whl"
printf '%s  %s\n' 249ccf108509d643ddaf38979dac48c99e9e251f597173d8553a30d7a6423104 "${work}/asciinema.whl" | sha256sum --check -
python3 -m zipfile -e "${work}/asciinema.whl" "${work}/asciinema"
