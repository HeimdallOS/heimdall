#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
set -euo pipefail

: "${TALOSCTL:?Set the HeimdallOS client binary}"
: "${COMPAT_RELEASE_DIR:?Set the verified release assets directory}"
[[ "${COMPAT_OS_VERSION:-v1.15.0-heimdall.1}" == v1.15.* ]] || {
  echo 'Update the pinned upstream client releases for this OS minor version' >&2
  exit 1
}
root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
work="$(mktemp -d "${TMPDIR:-/tmp}/heimdall-compat-clients.XXXXXX")"
trap 'rm -rf "${work}"' EXIT
umask 077
export COMPAT_NODE_ACTION="${root}/hack/heimdall/compat-client-case.sh"
export COMPAT_MEMORY=4096
export COMPAT_NODE_IP="${COMPAT_NODE_IP:-172.28.70.2}"
for pair in upstream-same-heimdall upstream-previous-heimdall heimdall-upstream; do
  if [[ -n "${COMPAT_PAIR_FILTER:-}" && "${COMPAT_PAIR_FILTER}" != "${pair}" ]]; then
    continue
  fi
  case "${pair}" in
    upstream-same-heimdall)
      export COMPAT_CLIENT="${COMPAT_RELEASE_DIR}/v1.15.0-rc.0/talosctl-linux-amd64"
      target=heimdall
      ;;
    upstream-previous-heimdall)
      export COMPAT_CLIENT="${COMPAT_RELEASE_DIR}/v1.14.8/talosctl-linux-amd64"
      target=heimdall
      ;;
    heimdall-upstream)
      export COMPAT_CLIENT="${TALOSCTL}"
      target=v1.15.0-rc.0
      ;;
  esac
  export COMPAT_ASSETS="${COMPAT_RELEASE_DIR}/${target}"
  if [[ "${target}" == heimdall ]]; then
    export COMPAT_INSTALLER="ghcr.io/heimdallos/installer:${COMPAT_OS_VERSION:-v1.15.0-heimdall.1}"
  else
    export COMPAT_INSTALLER="factory.talos.dev/metal-installer/376567988ad370138ad8b2698212367b8edcb69b5fd68c80be1f2ec7d603b4ba:${target}"
  fi
  directory="${work}/${pair}"
  mkdir "${directory}"
  printf '\nCOMPAT_START %s gen-config\n' "${pair}"
  "${COMPAT_CLIENT}" gen config compat "https://${COMPAT_NODE_IP}:6443" \
    --talos-version v1.13.13 --kubernetes-version "${COMPAT_K8S_FROM:-1.36.0}" \
    --install-disk /dev/vda --install-image "${COMPAT_INSTALLER}" \
    --config-patch '{"cluster":{"allowSchedulingOnControlPlanes":true,"discovery":{"enabled":false},"network":{"podSubnets":["172.30.0.0/16"],"serviceSubnets":["172.31.0.0/16"]}}}' \
    --output-dir "${directory}"
  "${COMPAT_CLIENT}" validate --config "${directory}/controlplane.yaml" --mode metal
  printf 'COMPAT_PASS %s gen-config\n' "${pair}"
  if [[ "${COMPAT_EXTERNAL_NODE:-false}" == true ]]; then
    "${COMPAT_NODE_ACTION}" "${directory}/controlplane.yaml" "${pair}"
  else
    "${root}/hack/heimdall/compat-accept.sh" "${directory}/controlplane.yaml" "${pair}"
  fi
done
