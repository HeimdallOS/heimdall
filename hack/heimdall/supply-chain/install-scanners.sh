#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
set -euo pipefail
bin="${1:?provide a tool directory}"
[[ "$(uname -m)" == x86_64 ]] || { echo 'scanner installer requires amd64' >&2; exit 1; }
mkdir -p "${bin}"
work="$(mktemp -d)"
trap 'rm -rf "${work}"' EXIT
fetch() {
  curl --connect-timeout 15 --max-time 180 --retry 3 -fsSL "$1" -o "${work}/$3.tar.gz"
  echo "$2  ${work}/$3.tar.gz" | sha256sum -c -
  tar -xzf "${work}/$3.tar.gz" -C "${bin}" "$3"
}
fetch https://github.com/anchore/grype/releases/download/v0.122.1/grype_0.122.1_linux_amd64.tar.gz \
  f1ba7e2917ee1395618de20a98da0aa7c0fb1788927797651047c50502a37538 grype
fetch https://github.com/aquasecurity/trivy/releases/download/v0.77.0/trivy_0.77.0_Linux-64bit.tar.gz \
  c9504e6ff8184b91e8e7266c84ad8538f76347f1e5488e07cb083855883cd9a6 trivy
