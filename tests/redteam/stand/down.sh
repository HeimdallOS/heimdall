#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
#
# Destroys the cluster of one release line and removes its state, including
# the admin credentials. Results of earlier rounds stay where they are.
#
# Usage: tests/redteam/stand/down.sh <line>

set -euo pipefail

LINE="${1:?usage: down.sh <line>}"
: "${TALOSCTL:?TALOSCTL must point at talosctl}"
STAND_ROOT="${STAND_ROOT:-/var/lib/heimdall-redteam/stand}"
dir="${STAND_ROOT}/${LINE}"

"${TALOSCTL}" cluster destroy --provisioner qemu --name "redteam-${LINE//./-}" --state "${dir}/clusters" >/dev/null 2>&1 || true
rm -rf "${dir}"
echo "stand ${LINE}: cluster destroyed"
