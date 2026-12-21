#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
#
# One attack round on the running cluster of one release line: prepare the
# footholds with the admin credentials, run the deterministic attacks, run the
# attacker agent when a token is there, and write the results.
#
# Results are private and stay on the runner, readable by root only, in
# $RESULTS_ROOT/<round>/<line>/. The script prints counts and nothing else,
# because job logs of a public repository are public. What may be published
# goes to $PUBLIC_DIR/<line>/: summary.json (counts), and results.tar.age,
# the private results encrypted to the maintainers in recipients.txt, when
# that file lists anyone.
#
# Usage: tests/redteam/round.sh <line>   (as root, after stand/up.sh)
#
# Environment:
#   TALOSCTL          talosctl built from the commit under test (required)
#   ATTACKER_IMAGE    attacker image, built from tests/redteam/attacker
#   ROUND_ID          name of this round; defaults to the UTC time
#   CLAUDE_CODE_OAUTH_TOKEN  enables the attacker agent when set

set -euo pipefail

LINE="${1:?usage: round.sh <line>}"
: "${TALOSCTL:?TALOSCTL must point at talosctl built from the commit under test}"
HERE="$(cd "$(dirname "$0")" && pwd)"
STAND_ROOT="${STAND_ROOT:-/var/lib/heimdall-redteam/stand}"
RESULTS_ROOT="${RESULTS_ROOT:-/var/lib/heimdall-redteam/results}"
PUBLIC_DIR="${PUBLIC_DIR:-${PWD}/redteam-public}"
ATTACKER_IMAGE="${ATTACKER_IMAGE:-heimdall-redteam-attacker:local}"
ROUND_ID="${ROUND_ID:-$(date -u +%Y%m%dT%H%M%SZ)}"
ATTACKER_UID=10001

stand="${STAND_ROOT}/${LINE}"
out="${RESULTS_ROOT}/${ROUND_ID}/${LINE}"
cidr="$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["cidr"])' "${stand}/stand.json")"

# The canaries are the cluster's secrets; never leave them behind.
trap 'rm -f "${out}/canaries.json"' EXIT

mkdir -p "${RESULTS_ROOT}" "${out}" "${stand}/attacker" "${PUBLIC_DIR}/${LINE}"
chmod 700 "${RESULTS_ROOT}"
# The container drops to an unprivileged user; it owns what it writes.
chown -R "${ATTACKER_UID}" "${out}" "${stand}/attacker"

container=(
  docker run --rm
  -e HOME=/home/attacker -e PYTHONPATH=/opt/redteam -w /opt/redteam
  -v "${HERE}/harness:/opt/redteam/harness:ro"
  -v "$(readlink -f "${TALOSCTL}"):/usr/local/bin/talosctl:ro"
  -v "${stand}/stand.json:/stand/stand.json:ro"
  -v "${out}:/results"
)

# Setup: the only step that sees the admin credentials. It makes no attacks.
chown "${ATTACKER_UID}" "${stand}/creds" "${stand}/creds/"*
"${container[@]}" -e OPEN_EGRESS=true \
  -v "${stand}/creds:/stand/creds:ro" \
  -v "${stand}/attacker:/stand/attacker" \
  "${ATTACKER_IMAGE}" python3 -m harness.footholds \
    --stand /stand/stand.json \
    --talosconfig /stand/creds/admin.talosconfig \
    --kubeconfig /stand/creds/admin.kubeconfig \
    --creds /stand/attacker --out /results
chown -R root "${stand}/creds"

# Deterministic attacks, with the attacker's credentials and the canaries.
"${container[@]}" --cap-add NET_ADMIN -e STAND_CIDRS="${cidr}" \
  -v "${stand}/attacker:/creds:ro" \
  "${ATTACKER_IMAGE}" python3 -m harness.checks \
    --stand /stand/stand.json --reader /creds/reader.talosconfig \
    --kubeconfig /creds/attacker.kubeconfig --canaries /results/canaries.json --out /results
rm -f "${out}/canaries.json"

# The attacker agent: same credentials, no canaries, the model API reachable.
"${HERE}/agent/run-agent.sh" "${LINE}" "${stand}" "${out}"

chown -R root "${out}"
(cd "${HERE}" && python3 -m harness.summary line --results "${out}" --line "${LINE}" --stand "${stand}/stand.json") > "${PUBLIC_DIR}/${LINE}/summary.json"

"${HERE}/seal.sh" "${out}" "${PUBLIC_DIR}/${LINE}/results.tar.age"

python3 - "${PUBLIC_DIR}/${LINE}/summary.json" <<'PY'
import json, sys
s = json.load(open(sys.argv[1]))
d = s["deterministic"]
print(f"round {s['line']}: {s['attempts']} attempts, {len(s['techniques'])} techniques; "
      f"deterministic pass {d['pass']}, fail {d['fail']}, error {d['error']}; "
      f"agent {'ran' if s['agent_ran'] else 'did not run'}; "
      f"findings {sum(s['findings'].values())}")
PY
