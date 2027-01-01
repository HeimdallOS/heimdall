#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
#
# End-to-end test of the in-cluster discovery service (docs/design/0002-in-cluster-discovery.md).
#
# Boots a QEMU cluster of three control plane nodes and one worker with KubeSpan and the default
# forced routing, from configuration generated with the defaults of `talosctl cluster create`,
# which point discovery at the cluster endpoint. Traffic to discovery.talos.dev is rejected on the
# runner, and every DNS query of the nodes is recorded. The test then checks that:
#
#   - discoveryd runs on every control plane node and not on the worker;
#   - every node lists all four members and has every KubeSpan peer up;
#   - kubectl may reset and upgrade one of the three control plane nodes, because etcd keeps
#     quorum without it (hack/heimdall/e2e-nodeapi-quorum.sh; no other suite has three);
#   - the member list stays complete after discoveryd restarts on one control plane node,
#     and that the restarted service restored its state from the snapshot;
#   - the member list stays complete while one control plane node reboots, and the node
#     rejoins the mesh after the reboot;
#   - no node looked up discovery.talos.dev.
#
# Run it through `make e2e-discovery` after the build, as root (the QEMU provisioner needs it);
# hack/heimdall/e2e-qemu.sh does that.

set -eou pipefail

source ./hack/test/e2e.sh

PROVISIONER=qemu
CLUSTER_NAME="e2e-discovery"
LOG_ARCHIVE_SUFFIX="${GITHUB_STEP_NAME:-e2e-discovery}"

CIDR=172.20.1.0/24
CONTROL_PLANES=(172.20.1.2 172.20.1.3 172.20.1.4)
WORKER=172.20.1.5
ALL_NODES=("${CONTROL_PLANES[@]}" "${WORKER}")
EXPECTED_MEMBERS=${#ALL_NODES[@]}
HOSTED_SERVICE=discovery.talos.dev

DNS_CAPTURE="${TMP}/dns.txt"
# TRANSCRIPT records the commands that show the result and their output, for the documentation.
TRANSCRIPT="${TMP}/transcript.txt"
BLOCKED_ADDRS=()
CAPTURE_PID=

QEMU_FLAGS=()

case "${WITH_UEFI:-none}" in
  none)
    ;;
  *)
    QEMU_FLAGS+=("--with-uefi=${WITH_UEFI}")
    ;;
esac

case "${WITH_CONFIG_PATCH:-none}" in
  none)
    ;;
  *)
    QEMU_FLAGS+=("--config-patch=${WITH_CONFIG_PATCH}")
    ;;
esac

function log {
  echo "==> $*" >&2
}

# cast_event appends one output event with the text to the asciicast recording.
function cast_event {
  local now
  now=$(date +%s.%N)

  jq -cn --argjson t "$(awk -v now="${now}" -v start="${CAST_START}" 'BEGIN { printf "%.3f", now - start }')" --arg text "$1" '[$t, "o", $text]' >> "${CAST}"
}

# show runs talosctl with the arguments and writes the command and its output to the transcript
# and, with their real timing, to an asciicast recording.
function show {
  local output

  cast_event "\$ talosctl $*"$'\r\n'
  output=$("${TALOSCTL}" "$@" 2>&1)
  cast_event "${output//$'\n'/$'\r\n'}"$'\r\n\r\n'

  printf '$ talosctl %s\n%s\n\n' "$*" "${output}" | tee -a "${TRANSCRIPT}"
}

# block_hosted_service rejects traffic from the cluster to the hosted discovery service, so a node
# that tried to use it could not reach it.
function block_hosted_service {
  mapfile -t BLOCKED_ADDRS < <(getent ahostsv4 "${HOSTED_SERVICE}" | awk '{print $1}' | sort -u)

  for addr in "${BLOCKED_ADDRS[@]}"; do
    iptables -I FORWARD -s "${CIDR}" -d "${addr}" -j REJECT
  done

  log "rejecting traffic from ${CIDR} to ${HOSTED_SERVICE} (${BLOCKED_ADDRS[*]:-no addresses})"
}

function unblock_hosted_service {
  for addr in "${BLOCKED_ADDRS[@]}"; do
    iptables -D FORWARD -s "${CIDR}" -d "${addr}" -j REJECT || true
  done
}

# start_dns_capture records the DNS queries that the nodes send, before NAT on the bridge.
function start_dns_capture {
  tcpdump -i any -n -l -s 0 "src net ${CIDR} and port 53" > "${DNS_CAPTURE}" 2>"${TMP}/tcpdump.log" &
  CAPTURE_PID=$!
  sleep 2
}

function stop_dns_capture {
  if [[ -n "${CAPTURE_PID}" ]]; then
    kill "${CAPTURE_PID}" 2>/dev/null || true
    wait "${CAPTURE_PID}" 2>/dev/null || true
    CAPTURE_PID=
  fi
}

function create_cluster {
  build_registry_mirrors

  "${TALOSCTL}" cluster create \
    --provisioner="${PROVISIONER}" \
    --name="${CLUSTER_NAME}" \
    --kubernetes-version="${KUBERNETES_VERSION}" \
    --controlplanes="${#CONTROL_PLANES[@]}" \
    --workers=1 \
    --disk=6144 \
    --disk-preallocate=false \
    --mtu=1430 \
    --memory=3072 \
    --memory-workers=2048 \
    --cpus=2 \
    --cpus-workers=2 \
    --cidr="${CIDR}" \
    --install-image="${INSTALLER_IMAGE}" \
    --with-init-node=false \
    --with-kubespan \
    --cni-bundle-url="${ARTIFACTS}/talosctl-cni-bundle-\${ARCH}.tar.gz" \
    "${REGISTRY_MIRROR_FLAGS[@]}" \
    "${QEMU_FLAGS[@]}"

  "${TALOSCTL}" config node "${CONTROL_PLANES[0]}"
}

function destroy_cluster {
  stop_dns_capture
  unblock_hosted_service

  "${TALOSCTL}" cluster destroy \
    --name "${CLUSTER_NAME}" \
    --provisioner "${PROVISIONER}" \
    --save-cluster-logs-archive-path="/tmp/logs-${LOG_ARCHIVE_SUFFIX}.tar.gz" \
    --save-support-archive-path="/tmp/support-${LOG_ARCHIVE_SUFFIX}.zip" || true
}

# retry runs a check every RETRY_INTERVAL seconds (10 by default) until it passes or the timeout
# (in seconds) runs out.
function retry {
  local timeout=$1
  shift

  local deadline=$((SECONDS + timeout))

  until "$@"; do
    if (( SECONDS >= deadline )); then
      log "timed out after ${timeout}s: $*"

      return 1
    fi

    sleep "${RETRY_INTERVAL:-10}"
  done
}

function member_count {
  "${TALOSCTL}" -n "$1" get members -o json | jq -s 'length'
}

# members_complete checks that every listed node sees every member of the cluster.
function members_complete {
  local node count

  for node in "$@"; do
    count=$(member_count "${node}" 2>/dev/null || echo 0)

    if [[ "${count}" != "${EXPECTED_MEMBERS}" ]]; then
      log "${node} lists ${count} of ${EXPECTED_MEMBERS} members"

      return 1
    fi
  done
}

# kubespan_up checks that every listed node has a KubeSpan peer for every other node, all up.
function kubespan_up {
  local node peers up

  for node in "$@"; do
    peers=$("${TALOSCTL}" -n "${node}" get kubespanpeerstatuses -o json 2>/dev/null | jq -s 'length' || echo 0)
    up=$("${TALOSCTL}" -n "${node}" get kubespanpeerstatuses -o json 2>/dev/null | jq -s '[.[] | select(.spec.state == "up")] | length' || echo 0)

    if [[ "${peers}" != "$((EXPECTED_MEMBERS - 1))" || "${up}" != "${peers}" ]]; then
      log "${node} has ${up} of ${peers} KubeSpan peers up, expected $((EXPECTED_MEMBERS - 1))"

      return 1
    fi
  done
}

function discoveryd_running {
  local node=$1

  "${TALOSCTL}" -n "${node}" service discoveryd 2>/dev/null | grep -Eq '^STATE +Running' &&
    "${TALOSCTL}" -n "${node}" service discoveryd 2>/dev/null | grep -Eq '^HEALTH +OK'
}

function node_ready {
  "${TALOSCTL}" -n "$1" version >/dev/null 2>&1
}

function check_discoveryd_placement {
  local node

  for node in "${CONTROL_PLANES[@]}"; do
    retry 300 discoveryd_running "${node}"
    log "discoveryd runs on ${node}"
  done

  if "${TALOSCTL}" -n "${WORKER}" service discoveryd >/dev/null 2>&1; then
    log "discoveryd is defined on the worker ${WORKER}, but only control plane nodes run it"

    return 1
  fi

  log "discoveryd does not run on the worker ${WORKER}"
}

function check_members_and_kubespan {
  retry 600 members_complete "${ALL_NODES[@]}"
  log "every node lists ${EXPECTED_MEMBERS} members"

  retry 600 kubespan_up "${ALL_NODES[@]}"
  log "every node has all KubeSpan peers up"

  show -n "${CONTROL_PLANES[0]}" service discoveryd
  show -n "${WORKER}" get members
  show -n "${WORKER}" get affiliates --namespace cluster-raw
  show -n "${WORKER}" get kubespanpeerstatuses
}

# check_nodeapi_quorum runs the quorum checks of the node API and adds their output to the transcript.
function check_nodeapi_quorum {
  get_kubeconfig
  hack/heimdall/e2e-nodeapi-quorum.sh | tee -a "${TRANSCRIPT}"
}

function check_restart {
  local node=${CONTROL_PLANES[1]}

  log "restarting discoveryd on ${node}"
  "${TALOSCTL}" -n "${node}" service discoveryd restart

  retry 300 discoveryd_running "${node}"

  if ! "${TALOSCTL}" -n "${node}" logs discoveryd | grep -q 'restored snapshot'; then
    log "discoveryd on ${node} did not restore its state from the snapshot"
    "${TALOSCTL}" -n "${node}" logs discoveryd | tail -n 20

    return 1
  fi

  log "discoveryd on ${node} restored its state from the snapshot"
  show -n "${node}" logs discoveryd

  retry 300 members_complete "${ALL_NODES[@]}"
  log "the member list stayed complete after the restart"
}

function check_reboot {
  local node=${CONTROL_PLANES[2]}
  local others=("${CONTROL_PLANES[0]}" "${CONTROL_PLANES[1]}" "${WORKER}")

  log "rebooting ${node}"
  "${TALOSCTL}" -n "${node}" reboot --wait=false

  # The node goes down some time after the request, and with kexec it is back within seconds. A
  # longer interval can miss that it was down, and so can a request that waits until it is back.
  RETRY_INTERVAL=1 retry 300 bash -c "! timeout 2 '${TALOSCTL}' -n '${node}' version >/dev/null 2>&1"
  log "${node} is down"

  members_complete "${others[@]}"
  log "the other nodes list all members while ${node} is down"
  show -n "${WORKER}" get members

  retry 900 node_ready "${node}"
  retry 300 discoveryd_running "${node}"
  log "${node} is back and runs discoveryd"

  retry 600 members_complete "${ALL_NODES[@]}"
  retry 600 kubespan_up "${ALL_NODES[@]}"
  log "after the reboot, every node lists all members and has all KubeSpan peers up"
}

function check_no_hosted_lookups {
  stop_dns_capture

  local queries
  queries=$(grep -c ' A? \| AAAA? ' "${DNS_CAPTURE}" || true)

  log "the nodes sent ${queries} DNS queries during the test"

  if grep -i "${HOSTED_SERVICE}" "${DNS_CAPTURE}"; then
    log "a node looked up ${HOSTED_SERVICE}"

    return 1
  fi

  log "no node looked up ${HOSTED_SERVICE}"
  echo "DNS queries sent by the nodes: ${queries}; queries for ${HOSTED_SERVICE}: 0" >> "${TRANSCRIPT}"
}

trap destroy_cluster SIGINT EXIT

for tool in jq tcpdump iptables getent; do
  command -v "${tool}" >/dev/null || { log "${tool} is required"; exit 1; }
done

: > "${TRANSCRIPT}"
CAST="${TMP}/discovery.cast"
CAST_START=$(date +%s.%N)
echo '{"version": 2, "width": 120, "height": 36, "env": {"SHELL": "/bin/bash", "TERM": "xterm-256color"}}' > "${CAST}"

block_hosted_service
start_dns_capture
create_cluster

check_discoveryd_placement
check_members_and_kubespan
check_nodeapi_quorum
check_restart
check_reboot
check_no_hosted_lookups

log "in-cluster discovery works"
