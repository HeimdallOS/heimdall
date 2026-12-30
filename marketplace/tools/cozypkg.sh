#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
# Puts cozypkg, Cozystack's package tool, into a directory:
#
#   cozypkg.sh <directory>
set -euo pipefail

VERSION=v1.8.1
os="$(uname -s | tr '[:upper:]' '[:lower:]')"
arch="$(uname -m | sed 's/x86_64/amd64/; s/aarch64/arm64/')"
mkdir -p "${1:?say where cozypkg goes}"
out="$(cd "$1" && pwd)"
tmp="$(mktemp -d)"
trap 'rm -rf "${tmp}"' EXIT

# The digests stand here and are not taken from the release, whose files could be
# replaced together with their list of digests.
case "${os}-${arch}" in
  darwin-amd64) digest=6459f2bddfa592d5c36507d15fda9cac9146078fdb08fe2240818a9ef669f15c ;;
  darwin-arm64) digest=d3ab4dc3a598665b8e0db0a7160cabec0022b4ecd4fe3fd8bfd1edf71937e8cb ;;
  linux-amd64) digest=897233ef0c7d00122d01c0708548a3348c68ee85aed996a9705bd3b4fe5e1fc4 ;;
  linux-arm64) digest=d5d080c9a3c868e9d7f61f8216d521bd330169bfb274971205cc7d66df5a17a5 ;;
  *) echo "there is no cozypkg for ${os}-${arch}" >&2; exit 1 ;;
esac

cd "${tmp}"
curl -fsSLO "https://github.com/cozystack/cozystack/releases/download/${VERSION}/cozypkg-${os}-${arch}.tar.gz"
echo "${digest}  cozypkg-${os}-${arch}.tar.gz" | shasum -a 256 --check --quiet
tar -xzf "cozypkg-${os}-${arch}.tar.gz" -C "${out}" cozypkg
"${out}/cozypkg" --version
