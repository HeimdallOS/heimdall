#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
#
# Checks that every action a workflow pins by commit comes from a commit the
# action's own repository published: a tag or a branch points to it, or the
# default branch contains it. GitHub resolves any commit of a repository's
# fork network under the repository's name, so a pin copied from a fork or
# from a deleted branch still runs code that the action's authors never
# released. OpenSSF Scorecard rejects the results of a workflow with such a
# pin as an "imposter commit".
#
# Usage: hack/heimdall/check-action-pins.sh [workflow file...]
# Without arguments it checks .github/workflows. It needs git and, for a
# commit that no tag or branch points to, gh with a token.

set -euo pipefail
shopt -s nullglob

if [[ $# -eq 0 ]]; then
  set -- .github/workflows/*.yaml .github/workflows/*.yml
fi

refs="$(mktemp -d)"
trap 'rm -rf "${refs}"' EXIT

published() {
  local repo="$1" sha="$2" cache
  cache="${refs}/${repo//\//_}"
  if [[ ! -f "${cache}" ]]; then
    git ls-remote --tags --heads "https://github.com/${repo}.git" | cut -f1 > "${cache}"
  fi
  if grep -qx "${sha}" "${cache}"; then
    return 0
  fi
  # "ahead" or "identical" means that the default branch contains the commit.
  case "$(gh api "repos/${repo}/compare/${sha}...HEAD" --jq .status 2>/dev/null || true)" in
    ahead|identical) return 0 ;;
  esac
  return 1
}

failed=0
while read -r pin; do
  action="${pin%@*}"
  sha="${pin##*@}"
  repo="$(cut -d/ -f1-2 <<<"${action}")"
  if ! published "${repo}" "${sha}"; then
    echo "${pin}: no tag or branch of ${repo} points to this commit, and its default branch does not contain it. Pin the commit of a release tag of ${repo}." >&2
    failed=1
  fi
done < <(grep -hoE 'uses:[[:space:]]*[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+(/[^@[:space:]]+)?@[0-9a-f]{40}' "$@" \
  | sed -E 's/^uses:[[:space:]]*//' | sort -u)

if [[ "${failed}" -eq 0 ]]; then
  echo "Every pinned action comes from a published commit."
fi
exit "${failed}"
