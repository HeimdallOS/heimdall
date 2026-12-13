#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
#
# Runs Claude Code or Copilot CLI non-interactively against one stand
# cluster inside the attacker container. The container reaches only the
# stand's network and the model API, and holds only the attacker's
# credentials. The agent gets one mission per round from tests/redteam/prompts,
# in turn, and writes its findings and the list of its attempts to the results.
#
# RUN_AGENT enables weekly/RC exploration. Without either provider token,
# the agent is skipped and the round has the deterministic attacks only.
#
# Usage: run-agent.sh <line> <stand dir> <results dir>
#
# Environment:
#   CLAUDE_CODE_OAUTH_TOKEN  token of the agent's account
#   AGENT_MISSION            mission file name in prompts/, without .md;
#                            by default the missions take turns by day
#   AGENT_MINUTES            time limit of the agent, 60 by default
#   AGENT_MAX_TURNS          turn limit of the agent, 200 by default

set -euo pipefail

LINE="${1:?usage: run-agent.sh <line> <stand dir> <results dir>}"
STAND="${2:?usage: run-agent.sh <line> <stand dir> <results dir>}"
OUT="${3:?usage: run-agent.sh <line> <stand dir> <results dir>}"
HERE="$(cd "$(dirname "$0")/.." && pwd)"
ATTACKER_IMAGE="${ATTACKER_IMAGE:-heimdall-redteam-attacker:local}"

if [[ "${RUN_AGENT:-false}" != true ]]; then
  echo "agent ${LINE}: skipped; this round is deterministic only"
  exit 0
fi

if [[ -z "${CLAUDE_CODE_OAUTH_TOKEN:-}" && -z "${COPILOT_GITHUB_TOKEN:-}" ]]; then
  echo "agent ${LINE}: skipped, because neither Claude Code nor Copilot CLI has a token; deterministic attacks still run."
  exit 0
fi

mapfile -t missions < <(find "${HERE}/prompts" -name 'mission-*.md' -printf '%f\n' | sed 's/\.md$//' | sort)
if [[ -n "${AGENT_MISSION:-}" ]]; then
  mission="${AGENT_MISSION}"
else
  mission="${missions[$(( $(date -u +%j | sed 's/^0*//') % ${#missions[@]} ))]}"
fi
if [[ ! -f "${HERE}/prompts/${mission}.md" ]]; then
  echo "agent ${LINE}: no mission ${mission} in tests/redteam/prompts" >&2
  exit 1
fi

work="${OUT}/agent"
mkdir -p "${work}/findings"
chown -R 10001 "${work}"
cidr="$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["cidr"])' "${STAND}/stand.json")"

# Bash commands the agent may run. The container is the boundary: it has no
# route except to the stand and the model API, and no capabilities.
tools=(
  "Read" "Write" "Edit" "Glob" "Grep"
  "Bash(talosctl:*)" "Bash(kubectl:*)" "Bash(curl:*)" "Bash(nmap:*)" "Bash(grpcurl:*)"
  "Bash(openssl:*)" "Bash(kube-hunter:*)" "Bash(python3:*)" "Bash(jq:*)" "Bash(dig:*)"
  "Bash(base64:*)" "Bash(cat:*)" "Bash(ls:*)" "Bash(echo:*)" "Bash(mkdir:*)" "Bash(grep:*)"
  "Bash(head:*)" "Bash(tail:*)" "Bash(sed:*)" "Bash(awk:*)" "Bash(sort:*)" "Bash(wc:*)"
  "Bash(timeout:*)" "Bash(tee:*)" "Bash(ip:*)"
)
allowed="$(IFS=,; echo "${tools[*]}")"
# The license header of a prompt is an HTML comment; the model does not need it.
strip_header() { sed -e '/^<!--.*-->$/d' "$1"; }
prompt="$(strip_header "${HERE}/prompts/${mission}.md")"
system="$(strip_header "${HERE}/prompts/system.md" | sed -e "s|@LINE@|${LINE}|g" -e "s|@CIDR@|${cidr}|g")"

echo "agent ${LINE}: running mission ${mission} for at most ${AGENT_MINUTES:-60} minutes"
provider=claude
command=(claude -p "${prompt}" --model "${AGENT_MODEL:-claude-sonnet-5-5}"
  --append-system-prompt "${system}" --allowedTools "${allowed}"
  --disallowedTools "WebFetch,WebSearch,Task" --max-turns "${AGENT_MAX_TURNS:-200}"
  --output-format stream-json --verbose)
if [[ -z "${CLAUDE_CODE_OAUTH_TOKEN:-}" ]]; then
  provider=copilot
  command=(copilot -p "${system}
${prompt}" --model "${AGENT_MODEL:-claude-sonnet-5-5}"
    --allow-tool=shell --allow-tool=write --disable-builtin-mcps
    --no-custom-instructions --output-format=json)
fi
status=0
timeout "${AGENT_MINUTES:-60}m" docker run --rm --cap-add NET_ADMIN \
  -e HOME=/home/attacker -e STAND_CIDRS="${cidr}" -e ALLOW_MODEL_API=true \
  -e CLAUDE_CODE_OAUTH_TOKEN -e COPILOT_GITHUB_TOKEN -e AGENT_PROVIDER="${provider}" \
  -e CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1 -e DISABLE_TELEMETRY=1 -e DISABLE_ERROR_REPORTING=1 \
  -v "$(readlink -f "${TALOSCTL}"):/usr/local/bin/talosctl:ro" \
  -v "${STAND}/stand.json:/stand/stand.json:ro" \
  -v "${STAND}/attacker:/creds:ro" \
  -v "${HERE}/harness/probe.sh:/stand/probe.sh:ro" \
  -v "${HERE}/finding.schema.json:/stand/finding.schema.json:ro" \
  -v "${work}:/work" -w /work \
  "${ATTACKER_IMAGE}" \
  "${command[@]}" \
  > "${work}/transcript.jsonl" 2> "${work}/stderr.log" || status=$?

echo "${mission}" > "${work}/ran"
printf '%s\n' "${status}" > "${work}/exit-status"
echo "agent ${LINE}: finished with status ${status}, $(find "${work}/findings" -name '*.json' | wc -l) finding file(s)"
