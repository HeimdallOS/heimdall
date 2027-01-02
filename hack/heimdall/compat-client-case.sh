#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
set -euo pipefail

: "${COMPAT_CLIENT:?Set the client under test}"
: "${COMPAT_INSTALLER:?Set the target OS installer image}"
config="${1:?configuration path is required}"
label="${2:?matrix label is required}"
directory="$(dirname "${config}")"
node="${COMPAT_NODE_IP:-172.28.70.2}"
client=("${COMPAT_CLIENT}" --talosconfig "${directory}/talosconfig" --nodes "${node}" --endpoints "${node}")
step() {
  local command=$1
  shift
  printf '\nCOMPAT_START %s %s\n' "${label}" "${command}"
  "$@"
  printf 'COMPAT_PASS %s %s\n' "${label}" "${command}"
}
capture() {
  local output=$1
  shift
  "$@" > "${output}"
  test -s "${output}"
}
bootstrap() {
  # The authenticated API can answer while the install sequence still runs.
  # Retry explicit readiness preconditions and refused connections during reboot.
  for ((attempt=0; attempt<120; attempt++)); do
    if timeout 30 "${client[@]}" bootstrap > "${directory}/bootstrap.txt" 2>&1; then
      cat "${directory}/bootstrap.txt"
      return 0
    fi
    if ! grep -Eq 'bootstrap is not available yet|time is not in sync yet|etcd is not ready yet|bootstrap is not allowed during unattended install|dial tcp .*:50000: connect: connection refused' "${directory}/bootstrap.txt"; then
      cat "${directory}/bootstrap.txt" >&2
      return 1
    fi
    sleep 5
  done
  cat "${directory}/bootstrap.txt" >&2
  return 1
}
step apply-config timeout 30 "${COMPAT_CLIENT}" --nodes "${node}" apply-config --insecure --file "${config}"
ready=false
for ((attempt=0; attempt<120; attempt++)); do
  if timeout 5 "${client[@]}" version >/dev/null 2>&1; then
    ready=true
    break
  fi
  sleep 5
done
[[ "${ready}" == true ]] || { echo 'Authenticated API did not become ready' >&2; exit 1; }
step bootstrap bootstrap
step health timeout 900 "${client[@]}" health --control-plane-nodes "${node}" --wait-timeout 14m
step version timeout 30 "${client[@]}" version
step etcd-snapshot timeout 120 "${client[@]}" etcd snapshot "${directory}/etcd.snapshot"
test -s "${directory}/etcd.snapshot"
step logs capture "${directory}/logs.txt" timeout 30 "${client[@]}" logs kubelet
step dmesg capture "${directory}/dmesg.txt" timeout 30 "${client[@]}" dmesg
# A dry-run flag is a client capability. Never fall back to a destructive reset.
if "${COMPAT_CLIENT}" reset --help | grep -q -- --dry-run; then
  step reset-dry-run timeout 30 "${client[@]}" reset --dry-run
else
  printf 'COMPAT_UNSUPPORTED %s reset-dry-run\n' "${label}"
fi
printf '\nCOMPAT_START %s upgrade-k8s\n' "${label}"
server_version="${COMPAT_OS_VERSION:-v1.15.0-heimdall.1}"
if timeout 1200 "${client[@]}" upgrade-k8s --to "${COMPAT_K8S_TO:-1.36.1}" > "${directory}/upgrade-k8s.txt" 2>&1; then
  cat "${directory}/upgrade-k8s.txt"
  printf 'COMPAT_PASS %s upgrade-k8s\n' "${label}"
  step health-after-k8s timeout 900 "${client[@]}" health --control-plane-nodes "${node}" --wait-timeout 14m
elif [[ "${label}" == upstream-previous-heimdall ]] &&
  grep -Fxq "node \"${node}\": compatibility with version ${server_version#v} is not supported" "${directory}/upgrade-k8s.txt"; then
  cat "${directory}/upgrade-k8s.txt"
  echo 'Known released-client limitation: https://github.com/HeimdallOS/heimdall/issues/123'
  printf 'COMPAT_UNSUPPORTED %s upgrade-k8s\n' "${label}"
else
  cat "${directory}/upgrade-k8s.txt" >&2
  exit 1
fi
# Reinstall the pinned target release. This exercises the upgrade API, but does
# not claim a version transition; the node still boots its pinned QEMU kernel.
step upgrade-reinstall timeout 900 "${client[@]}" upgrade --image "${COMPAT_INSTALLER}" --wait --timeout 14m
step health-after-upgrade timeout 900 "${client[@]}" health --control-plane-nodes "${node}" --wait-timeout 14m
