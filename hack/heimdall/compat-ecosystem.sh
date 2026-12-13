#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
set -euo pipefail

: "${TALOSCTL:?Set the HeimdallOS client binary}"
: "${COMPAT_RELEASE_DIR:?Set the verified release tools directory}"
root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
work="$(mktemp -d "${TMPDIR:-/tmp}/heimdall-compat-ecosystem.XXXXXX")"
trap 'rm -rf "${work}"' EXIT
umask 077
mkdir "${work}/bin"
ln -s "${TALOSCTL}" "${work}/bin/talosctl"
export PATH="${work}/bin:${PATH}"
export COMPAT_INSTALLER="ghcr.io/heimdallos/installer:${COMPAT_OS_VERSION:-v1.15.0-heimdall.1}"
export COMPAT_NODE_ACTION="${root}/hack/heimdall/compat-ecosystem-apply.sh"
export COMPAT_ASSETS="${COMPAT_RELEASE_DIR}/heimdall"
export COMPAT_MEMORY=4096
export COMPAT_NODE_IP="${COMPAT_NODE_IP:-172.28.70.2}"
export TF_VAR_installer="${COMPAT_INSTALLER}"
export TF_VAR_node="${COMPAT_NODE_IP}"
for COMPAT_TOOL in terraform talhelper talm; do
  if [[ -n "${COMPAT_TOOL_FILTER:-}" && "${COMPAT_TOOL_FILTER}" != "${COMPAT_TOOL}" ]]; then
    continue
  fi
  export COMPAT_TOOL
  export COMPAT_TOOL_WORK="${work}/${COMPAT_TOOL}"
  mkdir "${COMPAT_TOOL_WORK}"
  cd "${COMPAT_TOOL_WORK}"
  printf 'COMPAT_START ecosystem %s-generation\n' "${COMPAT_TOOL}"
  case "${COMPAT_TOOL}" in
    terraform)
      cp "${root}/tests/compat/ecosystem/terraform/"*.tf .
      cp "${root}/tests/compat/ecosystem/terraform/.terraform.lock.hcl" .
      "${COMPAT_RELEASE_DIR}/tofu/tofu" init -no-color -lockfile=readonly
      "${COMPAT_RELEASE_DIR}/tofu/tofu" validate -no-color
      "${COMPAT_RELEASE_DIR}/tofu/tofu" plan -no-color -out private.plan
      # The provider generates and applies its own configuration at apply time.
      touch config.yaml
      ;;
    talhelper)
      sed -e "s|ghcr.io/heimdallos/installer:v1.15.0-heimdall.1|${COMPAT_INSTALLER}|" \
        -e "s|172.28.70.2|${COMPAT_NODE_IP}|g" \
        "${root}/tests/compat/ecosystem/talhelper.yaml" > talconfig.yaml
      "${COMPAT_RELEASE_DIR}/talhelper/talhelper" genconfig --offline-mode \
        --config-file talconfig.yaml --out-dir generated
      "${TALOSCTL}" validate --config generated/compat-compat-cp.yaml --mode metal
      "${COMPAT_RELEASE_DIR}/talhelper/talhelper" gencommand apply \
        --config-file talconfig.yaml --out-dir generated --extra-flags=--insecure > apply.sh
      bash -n apply.sh
      cp generated/compat-compat-cp.yaml config.yaml
      ;;
    talm)
      "${COMPAT_RELEASE_DIR}/talm/talm" init --preset generic --name compat \
        --endpoints "${COMPAT_NODE_IP}" --talos-version v1.14.8
      "${COMPAT_RELEASE_DIR}/talm/talm" template --offline --full \
        --template templates/controlplane.yaml --nodes "${COMPAT_NODE_IP}" --endpoints "${COMPAT_NODE_IP}" \
        --set "advertisedSubnets[0]=${COMPAT_NODE_IP}/32" > node.yaml
      "${TALOSCTL}" validate --config node.yaml --mode metal
      cat > installer.yaml <<EOF
machine:
  install:
    disk: /dev/vda
    image: ${COMPAT_INSTALLER}
EOF
      cp node.yaml config.yaml
      ;;
  esac
  printf 'COMPAT_PASS ecosystem %s-generation\n' "${COMPAT_TOOL}"
  if [[ "${COMPAT_PREPARE_ONLY:-false}" != true ]]; then
    if [[ "${COMPAT_EXTERNAL_NODE:-false}" == true ]]; then
      "${COMPAT_NODE_ACTION}" "${COMPAT_TOOL_WORK}/config.yaml" "ecosystem-${COMPAT_TOOL}"
    else
      "${root}/hack/heimdall/compat-accept.sh" "${COMPAT_TOOL_WORK}/config.yaml" "ecosystem-${COMPAT_TOOL}"
    fi
  fi
done
