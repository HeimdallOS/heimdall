#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
#
# The long-running stand: keeps one cluster per release line up and runs
# attack rounds on them one after another, for ever. Fault-injection
# scenarios run on the same clusters at the same time, from their own loop:
#   runner loop -attach $STAND_ROOT/<line>/attach.yaml -scenarios tests/scenarios
# (tests/scenarios/runner), which stand/up.sh prepares for it.
#
# Usage: tests/redteam/loop.sh   (as root, on a long-lived runner)
#
# Environment: as round.sh, plus
#   ROUND_PAUSE   seconds between rounds, 600 by default
#   LINES         lines to keep, all of lines.yaml by default

set -euo pipefail

HERE="$(cd "$(dirname "$0")" && pwd)"
ROUND_PAUSE="${ROUND_PAUSE:-600}"
mapfile -t lines < <(if [[ -n "${LINES:-}" ]]; then tr ' ' '\n' <<<"${LINES}"; else python3 "${HERE}/lines.py" names; fi)

while true; do
  round="$(date -u +%Y%m%dT%H%M%SZ)"
  for line in "${lines[@]}"; do
    # A cluster that a scenario broke beyond repair is booted again.
    if ! "${HERE}/stand/up.sh" "${line}"; then
      echo "loop: the cluster of ${line} did not come up; next try in the next round" >&2
      continue
    fi
    ROUND_ID="${round}" PUBLIC_DIR="${PUBLIC_DIR:-/var/lib/heimdall-redteam/public}/${round}" \
      "${HERE}/round.sh" "${line}" || echo "loop: round ${round} on ${line} failed" >&2
  done
  sleep "${ROUND_PAUSE}"
done
