#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
#
# Makes the installation media that the virtual machines boot, out of a
# HeimdallOS release:
#
#   media.sh <directory>     writes heimdallos.iso there
#
# Nothing is built from sources. The release publishes its media for bare
# metal only, and a machine that boots them waits for somebody to send its
# configuration over the network. The imager of the same release makes media
# for NoCloud, which read it from a disk that KubeVirt attaches. The script
# checks the imager's signature first and runs it by digest.
#
# The release is the appVersion of the chart. Needs docker and cosign 3.
set -euo pipefail

out="${1:?say where the media go}"
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
version="v$(sed -n 's/^appVersion: *//p' "${here}/../repos/heimdallos/packages/apps/heimdallos/Chart.yaml")"
mkdir -p "${out}"
out="$(cd "${out}" && pwd)"

imager="ghcr.io/heimdallos/imager:${version}"
docker pull --quiet "${imager}" >&2
digest="$(docker image inspect --format '{{index .RepoDigests 0}}' "${imager}")"
cosign verify "${digest}" \
  --certificate-identity-regexp '^https://github\.com/HeimdallOS/heimdall/\.github/workflows/heimdall-release\.yaml@' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com >/dev/null
echo "verified ${digest}" >&2

docker run --rm --volume "${out}:/out" "${digest}" iso --arch amd64 --platform nocloud
sudo chown -R "$(id -u):$(id -g)" "${out}"
ls -l "${out}" >&2
mv "${out}"/*-amd64.iso "${out}/heimdallos.iso"
