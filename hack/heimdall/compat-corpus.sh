#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
set -euo pipefail

# Generate private credentials at run time, then validate each independent fixture.
# Generated configs contain private keys and must never be uploaded as artifacts.
: "${TALOSCTL:?Set TALOSCTL to the HeimdallOS client binary}"
root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
work="$(mktemp -d "${TMPDIR:-/tmp}/heimdall-compat-corpus.XXXXXX")"
trap 'rm -rf "${work}"' EXIT
umask 077

"${TALOSCTL}" gen config compat https://172.28.70.2:6443 --talos-version v1.13.13 \
  --install-disk /dev/vda --install-image "${COMPAT_INSTALLER:-ghcr.io/heimdallos/installer:v1.15.0-heimdall.1}" \
  --output-dir "${work}/base"
"${TALOSCTL}" validate --config "${work}/base/controlplane.yaml" --mode metal
for fixture in "${root}"/tests/compat/configs/*.yaml; do
  name="$(basename "${fixture}" .yaml)"
  printf '\nCOMPAT_START corpus %s\n' "${name}"
  base="${work}/base/controlplane.yaml"
  if [[ "${name}" == json6902 ]]; then
    # JSON6902 addresses one YAML document. Preserve the remaining documents.
    awk '/^---$/{exit} {print}' "${base}" > "${work}/single.yaml"
    base="${work}/single.yaml"
  fi
  "${TALOSCTL}" machineconfig patch "${base}" \
    --patch "@${fixture}" --output "${work}/${name}.yaml"
  if [[ "${name}" == json6902 ]]; then
    awk '/^---$/{copy=1} copy' "${work}/base/controlplane.yaml" >> "${work}/${name}.yaml"
  fi
  "${TALOSCTL}" validate --config "${work}/${name}.yaml" --mode metal
  if [[ -n "${COMPAT_ACCEPTOR:-}" ]]; then
    "${COMPAT_ACCEPTOR}" "${work}/${name}.yaml" "${name}"
  fi
done
