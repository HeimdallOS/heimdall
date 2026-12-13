#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
set -euo pipefail

: "${COMPAT_TOOL:?Set the ecosystem tool under test}"
: "${COMPAT_TOOL_WORK:?Set its private working directory}"
: "${COMPAT_RELEASE_DIR:?Set the verified release tools directory}"
cd "${COMPAT_TOOL_WORK}"
case "${COMPAT_TOOL}" in
  terraform)
    timeout 1200 "${COMPAT_RELEASE_DIR}/tofu/tofu" apply -auto-approve -no-color
    ;;
  talhelper)
    # talhelper emits talosctl commands; the task-local PATH selects our client.
    timeout 60 bash apply.sh
    ;;
  talm)
    timeout 120 "${COMPAT_RELEASE_DIR}/talm/talm" --root . apply \
      --file node.yaml --file installer.yaml --insecure \
      --skip-drift-preview --skip-resource-validation \
      --set 'advertisedSubnets[0]=172.28.70.0/24'
    ;;
  *) echo "Unknown tool: ${COMPAT_TOOL}" >&2; exit 2 ;;
esac
printf 'COMPAT_PASS ecosystem %s\n' "${COMPAT_TOOL}"
