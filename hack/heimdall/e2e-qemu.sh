#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
#
# Boots a QEMU cluster from the images in _out and the registry on the runner
# and runs the integration tests, through `make e2e-qemu`.
#
# The QEMU provisioner needs root. sudo drops the caller's environment, so the
# test settings (TAG, IMAGE_REGISTRY, QEMU_*, WITH_* and the others below) are
# passed through explicitly; without them the cluster would use the defaults of
# hack/test/e2e-qemu.sh, which are sized for Sidero's CI.
#
# Usage: hack/heimdall/e2e-qemu.sh, from the repository root, after the build.

set -euo pipefail

: "${TAG:?TAG must name the version that was built}"
: "${IMAGE_REGISTRY:?IMAGE_REGISTRY must name the registry the cluster pulls the installer from}"

TALOSCTL="_out/talosctl-linux-amd64"

if [[ ! -x "${TALOSCTL}" ]]; then
  echo "e2e-qemu: ${TALOSCTL} is missing; build it with make talosctl-linux-amd64 first" >&2
  exit 1
fi

settings=("PATH=${PATH}" "HOME=/root" "PWD=${PWD}")

while IFS= read -r setting; do
  settings+=("${setting}")
done < <(env | grep -E '^(TAG|ABBREV_TAG|SHA|USERNAME|IMAGE_REGISTRY|SHORT_INTEGRATION_TEST|REGISTRY_MIRROR_FLAGS|EXTRA_TEST_ARGS|INTEGRATION_TEST_RUN|CI|GITHUB_STEP_NAME|WITH_[A-Z0-9_]+|QEMU_[A-Z0-9_]+|NODEAPI_[A-Z0-9_]+)=' || true)

# A cluster left by an interrupted run holds the network and the disks.
sudo env "${settings[@]}" "${TALOSCTL}" cluster destroy --provisioner qemu --name e2e-qemu >/dev/null 2>&1 || true

# talosctl writes to the first talosconfig that exists: $TALOSCONFIG, then
# ~/.talos/config. hack/test/e2e.sh points TALOSCONFIG at a file it has not
# created yet, so a /root/.talos/config left by an earlier job takes the new
# cluster's context, while the integration tests read $TALOSCONFIG, find no
# endpoints and fail with "failed to determine endpoints". On a CI runner,
# root's own talosconfig and kubeconfig can only be such leftovers.
if [[ "${CI:-false}" == "true" ]]; then
  sudo rm -f /root/.talos/config /root/.kube/config
fi

if [[ "${CI:-false}" != "true" ]] || ! command -v asciinema >/dev/null; then
  exec sudo env "${settings[@]}" make e2e-qemu
fi

# Keep live evidence of integration checks beside the cluster log archives.
# The existing workflow collects /tmp/logs-*.tar.gz even when a test fails.
record_dir="$(mktemp -d /tmp/heimdall-e2e-record.XXXXXX)"
trap 'rm -rf "${record_dir}"' EXIT
printf -v test_command '%q ' sudo env "${settings[@]}" make e2e-qemu
# asciinema 2 does not return the child's status. Keep it explicitly so a
# recording can never turn a failed integration run into a successful job.
printf -v capture_command '%s; result=$?; printf "%%s\\n" "$result" > %q; exit "$result"' \
  "${test_command}" "${record_dir}/exit-status"
result=0
asciinema rec --quiet --cols 120 --rows 30 \
  --command "${capture_command}" "${record_dir}/integration.cast" || result=$?
if (( result == 0 )); then
  result=1
  if [[ -s "${record_dir}/exit-status" ]]; then
    read -r result < "${record_dir}/exit-status"
  fi
fi
tar -czf /tmp/logs-integration-recording.tar.gz -C "${record_dir}" integration.cast
exit "${result}"
