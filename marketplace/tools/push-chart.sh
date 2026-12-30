#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
#
# Pushes the chart of a staged catalog for clusters without Cozystack, and
# prints it with its digest.
#
#   push-chart.sh <staged catalog> <version> <oci://registry/path>
#
# PLAIN_HTTP=yes is for a registry on this computer, in a test.
set -euo pipefail

catalog="${1:?say where the staged catalog is}"
version="${2:?say which version: vX.Y.Z}"
registry="${3:?say where the chart goes}"
tmp="$(mktemp -d)"
trap 'rm -rf "${tmp}"' EXIT

helm package "${catalog}/packages/apps/heimdallos" --version "${version#v}" --destination "${tmp}" >/dev/null
said="$(helm push "${tmp}/heimdallos-${version#v}.tgz" "${registry}" ${PLAIN_HTTP:+--plain-http} 2>&1)" || { echo "${said}" >&2; exit 1; }
digest="$(sed -n 's/^Digest: //p' <<<"${said}")"
[ -n "${digest}" ] || { echo "helm push did not name a digest: ${said}" >&2; exit 1; }
echo "${registry#oci://}/heimdallos@${digest}"
