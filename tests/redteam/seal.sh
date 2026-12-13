#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
#
# Encrypts the private results of a round to the maintainers listed in
# tests/redteam/recipients.txt, so that the archive can travel as a workflow
# artifact of a public repository. Without recipients it writes nothing, and
# the results stay on the runner only.
#
# Usage: tests/redteam/seal.sh <results dir> <output file>

set -euo pipefail

SRC="${1:?usage: seal.sh <results dir> <output file>}"
DEST="${2:?usage: seal.sh <results dir> <output file>}"
RECIPIENTS="$(dirname "$0")/recipients.txt"

if ! grep -qvE '^\s*(#|$)' "${RECIPIENTS}"; then
  echo "seal: recipients.txt lists nobody, so the results stay on the runner in ${SRC}"
  exit 0
fi
if ! command -v age >/dev/null; then
  apt-get install -y --no-install-recommends age >/dev/null 2>&1 || {
    echo "seal: age is not installed and could not be installed; the results stay on the runner in ${SRC}" >&2
    exit 0
  }
fi
tar -C "${SRC}" -cz . | age --encrypt --recipients-file "${RECIPIENTS}" --output "${DEST}"
echo "seal: results encrypted to $(grep -cvE '^\s*(#|$)' "${RECIPIENTS}") recipient(s)"
