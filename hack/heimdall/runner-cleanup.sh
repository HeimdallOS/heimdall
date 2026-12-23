#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
#
# Frees disk space on a self-hosted runner. Our runners are VMs with small
# disks, and a job that fails or is cancelled can leave behind a QEMU cluster
# with preallocated disks, a registry full of images, and a build cache that
# grows with every run. When the root filesystem fills up, the runner goes
# offline and takes no more jobs.
#
# The script:
#   - stops the QEMU clusters it is told about and removes their state:
#     the processes recorded in the cluster's PID files, the qemu-system
#     processes whose command line points into the cluster directory, the
#     cluster bridge and the cluster directory itself;
#   - prunes the build cache of every running buildx builder down to a
#     limit;
#   - removes dangling docker volumes, such as the anonymous volumes of
#     removed registry containers;
#   - shrinks the systemd journal;
#   - prints the free space on the root filesystem and, with --min-free,
#     fails if less than that is left.
#
# Processes are found by PID files or by a pattern anchored at the start of
# the command line, which names the program that runs. An unanchored pattern
# would also match the shell that runs this script, or a sudo or timeout
# that runs talosctl, because their command lines contain the name too.
#
# Usage: hack/heimdall/runner-cleanup.sh [options]
#   --state DIR          state directory of the clusters named after it
#                        (default /root/.talos/clusters)
#   --cluster NAME       stop and remove the QEMU cluster NAME; repeatable
#   --all-clusters       stop every QEMU cluster on the runner, kill every
#                        qemu-system process and remove the local registry
#                        containers; only for a runner that runs no job
#   --talosctl PATH      talosctl binary used to destroy the clusters first
#   --keep-storage SIZE  build cache to keep per builder, in GB (default 10)
#   --journal-size SIZE  journal size to keep (default 500M)
#   --min-free GB        exit with status 2 if less is free on / afterwards
#
# The QEMU provisioner runs as root, so talosctl keeps cluster state in
# /root/.talos/clusters unless a workflow passes --state. --all-clusters also
# looks in the state directories of the scenario runs and the security stand.

set -euo pipefail

DEFAULT_STATE_DIR=/root/.talos/clusters
STATE_DIR="${DEFAULT_STATE_DIR}"
KEEP_STORAGE_GB=10
JOURNAL_SIZE=500M
MIN_FREE_GB=""
TALOSCTL=""
ALL_CLUSTERS=false
# Cluster directories to remove: the state directory and the cluster name.
clusters=()

# Where the workflows keep cluster state; --all-clusters looks in all of them.
KNOWN_STATE_GLOBS=(
  "${DEFAULT_STATE_DIR}"
  /var/lib/heimdall-scenarios/clusters
  '/var/lib/heimdall-redteam/stand/*/clusters'
  /var/lib/heimdall-cni-check/.talos/clusters
)

# Local registries the workflows start; --all-clusters removes them.
REGISTRY_CONTAINERS=(
  heimdall-e2e-registry
  heimdall-release-registry
  heimdall-scenario-registry
  heimdall-redteam-registry
)

usage() {
  sed -n '/^# Usage:/,/^# looks in/p' "$0" | sed 's/^# \{0,1\}//' >&2
  exit 1
}

while (( $# )); do
  case "$1" in
    --state) STATE_DIR="${2:?--state needs a directory}"; shift 2 ;;
    --cluster) clusters+=("${STATE_DIR}/${2:?--cluster needs a name}"); shift 2 ;;
    --all-clusters) ALL_CLUSTERS=true; shift ;;
    --talosctl) TALOSCTL="${2:?--talosctl needs a path}"; shift 2 ;;
    --keep-storage) KEEP_STORAGE_GB="${2:?--keep-storage needs a size in GB}"; shift 2 ;;
    --journal-size) JOURNAL_SIZE="${2:?--journal-size needs a size}"; shift 2 ;;
    --min-free) MIN_FREE_GB="${2:?--min-free needs a size in GB}"; shift 2 ;;
    -h|--help) usage ;;
    *) echo "runner-cleanup: unknown option $1" >&2; usage ;;
  esac
done

for number in "${KEEP_STORAGE_GB}" ${MIN_FREE_GB:+"${MIN_FREE_GB}"}; do
  if [[ ! "${number}" =~ ^[0-9]+$ ]]; then
    echo "runner-cleanup: ${number} is not a whole number of gigabytes" >&2
    exit 1
  fi
done

# Root is needed for the cluster state, the bridges and the journal. A
# runner user without sudo still gets the docker cleanup.
if (( EUID == 0 )); then
  SUDO=()
elif sudo -n true 2>/dev/null; then
  SUDO=(sudo -n)
else
  SUDO=()
  echo "runner-cleanup: no passwordless sudo; cluster and journal cleanup may fail" >&2
fi

log() {
  echo "runner-cleanup: $*"
}

# Never signal this shell, its parent or PID 1, whatever a PID file says.
is_foreign_pid() {
  local pid="$1"
  [[ "${pid}" =~ ^[0-9]+$ ]] && (( pid > 1 && pid != $$ && pid != PPID ))
}

# Sends TERM to the PIDs, waits up to 15 seconds, then sends KILL to the rest.
stop_pids() {
  local pid alive
  (( $# )) || return 0
  log "stopping processes $*"
  "${SUDO[@]}" kill -TERM "$@" 2>/dev/null || true
  for _ in $(seq 15); do
    alive=()
    for pid in "$@"; do
      if [[ -d "/proc/${pid}" ]]; then
        alive+=("${pid}")
      fi
    done
    (( ${#alive[@]} )) || return 0
    sleep 1
  done
  log "killing processes ${alive[*]}"
  "${SUDO[@]}" kill -KILL "${alive[@]}" 2>/dev/null || true
}

# PIDs of qemu-system processes. pgrep matches the process name only up to
# its first 15 characters, which cuts qemu-system-x86_64 to qemu-system-x86,
# so the patterns match the program path at the start of the command line.
qemu_pids() {
  pgrep -f '^([^ ]*/)?qemu-system-[a-z0-9_]+( |$)' || true
}

# PIDs of the talosctl helpers that serve a cluster: dhcpd, NFS, the JSON
# log receiver, the load balancer and the others. Workflows run talosctl as
# _out/talosctl-linux-amd64.
talosctl_pids() {
  pgrep -f '^([^ ]*/)?talosctl(-linux-[a-z0-9]+)?( |$)' || true
}

# Same bridge name as the QEMU provisioner gives the cluster network:
# "talos" and the first 8 hex digits of the SHA-256 of the network name.
bridge_name() {
  printf 'talos%s' "$(printf '%s' "$1" | sha256sum | cut -c1-8)"
}

# Takes the cluster directory: the state directory and the cluster name.
remove_cluster() {
  local dir="$1" name state pid pidfile cmdline
  local pids=()

  name="$(basename "${dir}")"
  state="$(dirname "${dir}")"

  if [[ ! "${name}" =~ ^[A-Za-z0-9][A-Za-z0-9._-]*$ || "${state}" != /* ]]; then
    echo "runner-cleanup: ${dir} is not a cluster directory; pass --state as an absolute path and a plain --cluster name" >&2
    return 1
  fi

  if [[ -n "${TALOSCTL}" && -x "${TALOSCTL}" ]] && "${SUDO[@]}" test -d "${dir}"; then
    log "destroying cluster ${name} with ${TALOSCTL}"
    "${SUDO[@]}" env HOME=/root timeout 300 "${TALOSCTL}" cluster destroy \
      --provisioner qemu --name "${name}" --state "${state}" >/dev/null 2>&1 || true
  fi

  # Whatever cluster destroy left: launchers, dhcpd, the load balancer,
  # NFS, swtpm and the other helpers write PID files into the cluster dir.
  while IFS= read -r pidfile; do
    pid="$("${SUDO[@]}" cat "${pidfile}" 2>/dev/null | tr -dc '0-9' || true)"
    if is_foreign_pid "${pid}" && [[ -d "/proc/${pid}" ]]; then
      pids+=("${pid}")
    fi
  done < <("${SUDO[@]}" find "${dir}" -name '*.pid' -type f 2>/dev/null || true)

  # A qemu-system process belongs to the cluster if its disks or sockets
  # are in the cluster directory.
  for pid in $(qemu_pids); do
    cmdline="$("${SUDO[@]}" cat "/proc/${pid}/cmdline" 2>/dev/null | tr '\0' ' ' || true)"
    if [[ "${cmdline}" == *"${dir}/"* ]] && is_foreign_pid "${pid}"; then
      pids+=("${pid}")
    fi
  done

  if (( ${#pids[@]} )); then
    mapfile -t pids < <(printf '%s\n' "${pids[@]}" | sort -un)
    stop_pids "${pids[@]}"
  fi

  remove_bridge "$(bridge_name "${name}")"

  if "${SUDO[@]}" test -e "${dir}"; then
    log "removing ${dir}"
    "${SUDO[@]}" rm -rf -- "${dir}"
  fi
}

remove_bridge() {
  local bridge="$1"
  if ip link show "${bridge}" >/dev/null 2>&1; then
    log "removing bridge ${bridge}"
    "${SUDO[@]}" ip link delete "${bridge}" 2>/dev/null || true
  fi
}

if [[ "${ALL_CLUSTERS}" == true ]]; then
  state_dirs=("${STATE_DIR}")
  for glob in "${KNOWN_STATE_GLOBS[@]}"; do
    # The globs point into root-only directories, so root expands them.
    mapfile -t -O "${#state_dirs[@]}" state_dirs < <("${SUDO[@]}" bash -c "shopt -s nullglob; printf '%s\\n' ${glob}" 2>/dev/null || true)
  done
  while IFS= read -r dir; do
    clusters+=("${dir}")
  done < <(printf '%s\n' "${state_dirs[@]}" | sort -u | while IFS= read -r state; do
    "${SUDO[@]}" find "${state}" -mindepth 1 -maxdepth 1 -type d 2>/dev/null || true
  done)
fi

for dir in ${clusters[@]+"${clusters[@]}"}; do
  remove_cluster "${dir}" || true
done

if [[ "${ALL_CLUSTERS}" == true ]]; then
  # No job runs on the runner, so every QEMU process, talosctl helper and
  # cluster bridge is left over from a job that did not clean up. Helpers
  # outlive a cluster whose directory was removed before they were stopped,
  # and NFS and the log receiver keep the cluster bridge address.
  mapfile -t leftover < <(for pid in $(qemu_pids) $(talosctl_pids); do is_foreign_pid "${pid}" && echo "${pid}"; done)
  if (( ${#leftover[@]} )); then
    stop_pids "${leftover[@]}"
  fi
  while IFS= read -r bridge; do
    remove_bridge "${bridge}"
  done < <(ip -o link show type bridge 2>/dev/null | awk -F': ' '{print $2}' | cut -d@ -f1 | grep -E '^talos[0-9a-f]{8}$' || true)

  # The scenario runs isolate their networks with nftables bridge tables.
  for table in $("${SUDO[@]}" nft list tables bridge 2>/dev/null | awk '/heimdall_/ {print $3}' || true); do
    log "removing nftables table bridge ${table}"
    "${SUDO[@]}" nft delete table bridge "${table}" || true
  done

  for container in "${REGISTRY_CONTAINERS[@]}"; do
    if docker container inspect "${container}" >/dev/null 2>&1; then
      log "removing container ${container}"
      docker rm -f -v "${container}" >/dev/null || true
    fi
  done

  "${SUDO[@]}" rm -rf /tmp/e2e
  "${SUDO[@]}" find /tmp -maxdepth 1 \( -name 'logs-*.tar.gz' -o -name 'support-*.zip' \) -type f -delete 2>/dev/null || true
fi

# A job that runs a container as root can leave root-owned files in the
# workspace, such as a Python __pycache__ directory. actions/checkout runs as
# the runner user and cannot delete them, so every later job on this runner
# fails at checkout. Give the workspace back to the runner user.
if [[ -n "${GITHUB_WORKSPACE:-}" && -d "${GITHUB_WORKSPACE}" ]]; then
  foreign=$("${SUDO[@]}" find "${GITHUB_WORKSPACE}" ! -user "$(id -u)" -print -quit 2>/dev/null || true)
  if [[ -n "${foreign}" ]]; then
    log "giving ${GITHUB_WORKSPACE} back to $(id -un): ${foreign} belongs to another user"
    "${SUDO[@]}" chown -R "$(id -u):$(id -g)" "${GITHUB_WORKSPACE}" || log "could not change the owner of ${GITHUB_WORKSPACE}"
  fi
fi

if command -v docker >/dev/null 2>&1; then
  keep_mb=$(( KEEP_STORAGE_GB * 1024 ))

  # Every workflow keeps its buildx builder between runs, so the cache of
  # each one grows until it is pruned. buildctl inside the builder container
  # is the same version as the daemon; buildx is the fallback.
  while IFS= read -r container; do
    builder="${container#buildx_buildkit_}"
    builder="${builder%0}"
    if docker exec "${container}" buildctl prune --keep-storage "${keep_mb}" >/dev/null; then
      log "pruned the build cache of ${builder} to ${KEEP_STORAGE_GB} GB"
    elif docker buildx prune --builder "${builder}" --force --keep-storage "${KEEP_STORAGE_GB}gb" >/dev/null; then
      log "pruned the build cache of ${builder} to ${KEEP_STORAGE_GB} GB with buildx"
    else
      log "could not prune the build cache of ${builder}"
    fi
  done < <(docker ps --filter name='^buildx_buildkit_' --format '{{.Names}}' || true)
  docker system df || true

  log "removing dangling docker volumes"
  docker volume prune --force >/dev/null || log "docker volume prune failed"
fi

if command -v journalctl >/dev/null 2>&1; then
  log "shrinking the journal to ${JOURNAL_SIZE}"
  "${SUDO[@]}" journalctl --vacuum-size="${JOURNAL_SIZE}" >/dev/null 2>&1 || log "journalctl --vacuum-size failed"
fi

df -h /

if [[ -n "${MIN_FREE_GB}" ]]; then
  free_gb=$(( $(df --output=avail -k / | tail -n 1) / 1024 / 1024 ))
  if (( free_gb < MIN_FREE_GB )); then
    echo "::error::runner ${RUNNER_NAME:-$(hostname)} has ${free_gb} GB free on /, below the ${MIN_FREE_GB} GB a job needs, even after cleanup. Free space on the runner by hand or grow its disk." >&2
    exit 2
  fi
  log "${free_gb} GB free on /, at least ${MIN_FREE_GB} GB needed"
fi
