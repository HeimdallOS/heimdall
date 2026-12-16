#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
# Verify the release directory before publishing it. The caller supplies the
# exact workflow identity; accepting an identity from the bundle would let a
# different workflow or repository sign replacement files.
set -euo pipefail

release_dir="${1:?usage: verify-release.sh <release-directory> <certificate-identity>}"
identity="${2:?provide the exact workflow certificate identity}"
issuer=https://token.actions.githubusercontent.com
cd "${release_dir}"

for manifest in sha256sum.txt sha512sum.txt; do
  cosign verify-blob --bundle "${manifest}.bundle" \
    --certificate-identity "${identity}" \
    --certificate-oidc-issuer "${issuer}" "${manifest}"
done
sha256sum --check --strict sha256sum.txt
sha512sum --check --strict sha512sum.txt

while read -r digest file; do
  if [[ ! "${digest}" =~ ^[0-9a-f]{64}$ || ! "${file}" =~ ^[a-zA-Z0-9][a-zA-Z0-9._-]*$ ]]; then
    echo "invalid release checksum entry: ${file}" >&2
    exit 1
  fi
  cosign verify-blob --bundle "${file}.bundle" \
    --certificate-identity "${identity}" \
    --certificate-oidc-issuer "${issuer}" "${file}"
done < sha256sum.txt

[[ -s images.txt ]]
installer_count=0
while read -r image; do
  if [[ ! "${image}" =~ ^ghcr.io/heimdallos/[a-z0-9-]+:[a-zA-Z0-9._-]+@sha256:[0-9a-f]{64}$ ]]; then
    echo "release image must name a HeimdallOS image by digest: ${image}" >&2
    exit 1
  fi
  cosign verify --certificate-identity "${identity}" \
    --certificate-oidc-issuer "${issuer}" "${image}" > /dev/null
  if [[ "${image}" == ghcr.io/heimdallos/installer:* ]]; then
    installer_count=$((installer_count + 1))
    cosign verify-attestation --type spdxjson \
      --certificate-identity "${identity}" \
      --certificate-oidc-issuer "${issuer}" "${image}" > /dev/null
  fi
done < images.txt
[[ "${installer_count}" == 1 ]]
echo 'Release signatures, installer SPDX attestation and checksums verified.'
