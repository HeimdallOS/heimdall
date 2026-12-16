#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
#
# Runs a build command and runs it again, up to four times in all, when it
# failed only because a container registry did not answer: a TLS handshake or
# a connection that timed out, or a registry status such as 401, 429 or 5xx
# for an image lookup. Any other failure, including a failed test inside the
# build, ends the script at once with the status of the command.
#
# A build looks up the tags of dozens of base images on ghcr.io and
# docker.io before it starts. ghcr.io sometimes refuses one of these lookups
# with 401 Unauthorized although the images are public, and the same lookup
# succeeds a minute later.
#
# Usage: hack/heimdall/retry-registry.sh <command> [args...]

set -uo pipefail

attempts="${RETRY_REGISTRY_ATTEMPTS:-4}"

# Lines that buildx prints when a registry request failed.
registry_error='ERROR: .*(failed to do request: (Head|Get|Post) "https://|unexpected status from (HEAD|GET) request to https://[^ ]+: (401|403|408|429|5[0-9][0-9])|failed to fetch (anonymous|oauth) token|failed to authorize|httpReadSeeker: failed open)'
# A RUN step of the build that failed, such as the unit tests.
step_error='did not complete successfully'

log="$(mktemp)"
trap 'rm -f "${log}"' EXIT

for ((attempt = 1; ; attempt++)); do
  "$@" 2>&1 | tee "${log}"
  status="${PIPESTATUS[0]}"

  if ((status == 0)); then
    exit 0
  fi

  if grep -Fq "${step_error}" "${log}" || ! grep -Eq "${registry_error}" "${log}"; then
    exit "${status}"
  fi

  if ((attempt == attempts)); then
    echo "retry-registry: $1 failed to reach a registry ${attempts} times; giving up" >&2
    exit "${status}"
  fi

  echo "retry-registry: $1 failed to reach a registry (attempt ${attempt} of ${attempts}); trying again in $((attempt * 30)) seconds" >&2
  sleep $((attempt * 30))
done
