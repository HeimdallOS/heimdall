#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
#
# Checks the commits between BASE and HEAD:
#   - every commit carries a DCO Signed-off-by line for its author;
#   - new source files are Apache-2.0, except exact upstream restorations;
#   - every new file of our test, CI and AI tooling has it as well: our
#     workflows, scenario and security stand data, and attack prompts;
#   - files copied or renamed from MPL-2.0 files keep the MPL-2.0 notice;
#   - modified MPL-2.0 files keep the MPL-2.0 notice.
#
# Usage: hack/heimdall/check-licenses.sh [BASE] [HEAD]
# BASE defaults to origin/main, HEAD defaults to HEAD.

set -euo pipefail

# Replace refs must not change the objects used to establish upstream provenance.
export GIT_NO_REPLACE_OBJECTS=1

# Reviewed upstream commits: the fork point and every Talos release tag the
# patch series was merged onto. Do not accept a caller-selected ref: a branch
# created by the same PR is not evidence that its new MPL code came from upstream.
# Each entry must be the commit of a tag in https://github.com/siderolabs/talos.
UPSTREAM_BASES=(
  60990b12d8c5914b9ae0cdfd45632d81d3342342 # fork point on upstream main
  b56a020b643a687ead2080f28d8eceaf88e34185 # v1.15.0
)

BASE="${1:-origin/main}"
HEAD="${2:-HEAD}"
MERGE_BASE="$(git merge-base "${BASE}" "${HEAD}")"

APACHE_RE='SPDX-License-Identifier:[[:space:]]*Apache-2\.0'
MPL_RE='Mozilla Public[[:space:]]*$|Mozilla Public License|SPDX-License-Identifier:[[:space:]]*MPL-2\.0'
HEADER_LINES=15

errors=0

fail() {
  echo "::error::$*" >&2
  errors=$((errors + 1))
}

# Source files that must carry a license header.
is_source() {
  local path="$1"
  case "${path}" in
    */testdata/*|testdata/*|vendor/*|*/vendor/*) return 1 ;;
    *.pb.go|*.pb.gw.go|*_string.go|*_string_linux.go|*_enumer.go|*zz_generated*) return 1 ;;
    *.go|*.sh|*.bash|*.py|*.proto|*.c|*.h|*.rs|*.ts|*.js|*.mjs) return 0 ;;
    Dockerfile|*/Dockerfile|*.Dockerfile|Makefile|*/Makefile|*.mk) return 0 ;;
  esac
  return 1
}

# Test, CI and AI tooling that HeimdallOS writes: Apache-2.0 like the code.
# JSON has no comments, so a JSON file carries the header in a "$comment"
# key or in a sidecar file named <file>.license.
is_tooling() {
  local path="$1"
  case "${path}" in
    .github/workflows/heimdall-*.yaml|.github/workflows/heimdall-*.yml) return 0 ;;
    tests/scenarios/*.yaml|tests/scenarios/*.yml|tests/scenarios/*.json) return 0 ;;
    tests/redteam/*.yaml|tests/redteam/*.yml|tests/redteam/*.json) return 0 ;;
    tests/redteam/prompts/*.md|tests/redteam/prompts/*.txt) return 0 ;;
  esac
  return 1
}

needs_header() { is_source "$1" || is_tooling "$1"; }

header_at() {
  # header_at <rev> <path>
  # head exits after the header, so git show of a long file ends with SIGPIPE; with pipefail
  # that status would make every header check fail, hence the "|| true".
  { git show "$1:$2" 2>/dev/null || true; } | head -n "${HEADER_LINES}"
}

has_mpl() { header_at "$1" "$2" | grep -Eq "${MPL_RE}"; }
has_apache() {
  header_at "$1" "$2" | grep -Eq "${APACHE_RE}" ||
    header_at "$1" "$2.license" | grep -Eq "${APACHE_RE}"
}

echo "Checking DCO sign-off for ${MERGE_BASE}..${HEAD}"
while read -r sha; do
  [ -z "${sha}" ] && continue
  author="$(git log -1 --format='%an <%ae>' "${sha}")"
  if ! git log -1 --format='%(trailers:key=Signed-off-by,valueonly)' "${sha}" | grep -Fqx "${author}"; then
    fail "commit ${sha:0:12} has no 'Signed-off-by: ${author}' line; amend it with 'git commit --amend --signoff'"
  fi
done < <(
  # Upstream commits come in with a merge of a reviewed release tag; their
  # authors signed nothing for HeimdallOS, and the DCO covers only our work.
  exclude=()
  for upstream in "${UPSTREAM_BASES[@]}"; do
    git cat-file -e "${upstream}^{commit}" 2>/dev/null && exclude+=("^${upstream}")
  done
  git rev-list --no-merges "${MERGE_BASE}..${HEAD}" "${exclude[@]}"
)

# tree_has_blob <commit> <blob>: require an ordinary file, not a symlink.
tree_has_blob() {
  git ls-tree -r "$1" | awk -v blob="$2" '
    ($1 == "100644" || $1 == "100755") && $3 == blob { found = 1 }
    END { exit !found }
  '
}

# restored_upstream_commit <path>: print a commit containing the exact bytes.
# Most restorations match the fork point. Search older versions only on a miss;
# --find-object limits the candidate trees to commits that changed this blob.
restored_upstream_commit() {
  local path="$1" upstream
  for upstream in "${UPSTREAM_BASES[@]}"; do
    restored_from "${upstream}" "${path}" && return 0
  done
  return 1
}

# restored_from <upstream> <path>: the upstream commit must be part of HEAD.
restored_from() {
  local UPSTREAM_BASE="$1" path="$2" blob candidates commit
  git cat-file -e "${UPSTREAM_BASE}^{commit}" 2>/dev/null || return 1
  git merge-base --is-ancestor "${UPSTREAM_BASE}" "${HEAD}" || return 1
  git ls-tree "${HEAD}" -- "${path}" | awk '
    $1 == "100644" || $1 == "100755" { found = 1 }
    END { exit !found }
  ' || return 1
  blob="$(git rev-parse "${HEAD}:${path}")" || return 1

  if tree_has_blob "${UPSTREAM_BASE}" "${blob}"; then
    echo "${UPSTREAM_BASE}"
    return 0
  fi

  candidates="$(git log -m --full-history --format=%H --find-object="${blob}" "${UPSTREAM_BASE}" --)" || return 1
  while read -r commit; do
    [ -n "${commit}" ] || continue
    if tree_has_blob "${commit}" "${blob}"; then
      echo "${commit}"
      return 0
    fi
  done <<<"${candidates}"
  return 1
}

# Restorations retain the original header, including its absence in upstream
# schemas. All other new files remain Apache-2.0; a notice alone is not provenance.
check_new() {
  local path="$1" hint="" upstream_commit
  case "${path}" in
    *.json) hint="; JSON has no comments, so put it in a \"\$comment\" key or in ${path}.license" ;;
  esac
  if has_mpl "${HEAD}" "${path}" && has_apache "${HEAD}" "${path}"; then
    fail "${path}: a file cannot carry both the Apache-2.0 header and the MPL-2.0 notice"
  elif has_apache "${HEAD}" "${path}"; then
    return 0
  elif upstream_commit="$(restored_upstream_commit "${path}")"; then
    echo "${path}: original upstream header retained; byte-identical upstream file in commit ${upstream_commit}"
  elif has_mpl "${HEAD}" "${path}"; then
    fail "${path}: added MPL file does not match verified upstream history at ${UPSTREAM_BASES[*]}; restore exact upstream bytes with reachable history, or use Apache-2.0 for new code"
  else
    fail "${path}: new files must carry 'SPDX-License-Identifier: Apache-2.0' in their first ${HEADER_LINES} lines${hint}, unless byte-identical to verified upstream history (see LICENSING.md)"
  fi
}

echo "Checking license headers for ${MERGE_BASE}..${HEAD}"
while IFS=$'\t' read -r status src dst; do
  case "${status}" in
    A)
      needs_header "${src}" && check_new "${src}"
      ;;
    C*|R*)
      if has_mpl "${MERGE_BASE}" "${src}"; then
        if is_source "${dst}" && ! has_mpl "${HEAD}" "${dst}"; then
          fail "${dst}: copied or renamed from the MPL-2.0 file ${src}, so it must keep the MPL-2.0 notice (see LICENSING.md)"
        fi
      fi
      if [[ "${status}" == C* ]] && needs_header "${dst}"; then
        # Copies are additions too. Similarity to existing MPL code does not
        # establish that the new file is an unchanged upstream restoration.
        check_new "${dst}"
      fi
      ;;
    M)
      is_source "${src}" || continue
      if has_mpl "${MERGE_BASE}" "${src}" && ! has_mpl "${HEAD}" "${src}"; then
        fail "${src}: an MPL-2.0 file keeps its notice when modified; to move it to Apache-2.0, follow LICENSING.md"
      fi
      ;;
  esac
done < <(git diff --name-status -M -C --find-copies-harder "${MERGE_BASE}" "${HEAD}")

if [ "${errors}" -gt 0 ]; then
  echo "${errors} problem(s) found." >&2
  exit 1
fi

echo "DCO and license headers are in order."
