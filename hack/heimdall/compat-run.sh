#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
set -euo pipefail

: "${COMPAT_RELEASE_DIR:?Set the verified release directory}"
root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
export COMPAT_ASSETS="${COMPAT_RELEASE_DIR}/heimdall"
export COMPAT_INSTALLER="ghcr.io/heimdallos/installer:${COMPAT_OS_VERSION:-v1.15.0-heimdall.1}"
case "${COMPAT_SUITE:-corpus}" in
  corpus)
    export COMPAT_ACCEPTOR="${root}/hack/heimdall/compat-accept.sh"
    "${root}/hack/heimdall/compat-corpus.sh"
    ;;
  clients) "${root}/hack/heimdall/compat-clients.sh" ;;
  ecosystem) "${root}/hack/heimdall/compat-ecosystem.sh" ;;
  capi) "${root}/hack/heimdall/compat-capi.sh" ;;
  full)
    result=0
    for suite in corpus clients ecosystem capi; do
      if ! COMPAT_SUITE="${suite}" "${root}/hack/heimdall/compat-run.sh"; then
        result=1
      fi
    done
    exit "${result}"
    ;;
  *) echo "Unknown compatibility suite: ${COMPAT_SUITE}" >&2; exit 2 ;;
esac
