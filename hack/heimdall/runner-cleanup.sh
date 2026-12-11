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
#   - prunes the build cache of the buildx builder down to a limit;
#   - removes dangling docker volumes, such as the anonymous volumes of
#     removed registry containers;
#   - shrinks the systemd journal;
#   - prints the free space on the root filesystem and, with --min-free,
#     fails if less than that is left.
#
# Processes are found by their exact name (pgrep -x) or by PID files, never
# by a pattern matched against whole command lines: such a pattern would
# also match the shell that runs this script.
#
# Usage: hack/heimdall/runner-cleanup.sh [options]
#   --cluster NAME       stop and remove the QEMU cluster NAME; repeatable
#   --all-clusters       stop every QEMU cluster on the runner, kill every
#                        qemu-system process and remove the local registry
#                        containers; only for a runner that runs no job
#   --talosctl PATH      talosctl binary used to destroy the clusters first
#   --builder NAME       buildx builder to prune (default heimdall-release)
#   --keep-storage SIZE  build cache to keep, in GB (default 15)
#   --journal-size SIZE  journal size to keep (default 500M)
#   --min-free GB        exit with status 2 if less is free on / afterwards
#
# The cluster state lives in /root/.talos/clusters, because the QEMU
# provisioner runs as root; CLUSTER_STATE_DIR overrides it.

set -euo pipefail

STATE_DIR="${CLUSTER_STATE_DIR:-/root/.talos/clusters}"
BUILDER="${BUILDER:-heimdall-release}"
KEEP_STORAGE_GB=15
JOURNAL_SIZE=500M
MIN_FREE_GB=""
TALOSCTL=""
ALL_CLUSTERS=false
clusters=()

usage() {
  sed -n '/^# Usage:/,/^# provisioner/p' "$0" | sed 's/^# \{0,1\}//' >&2
  exit 1
}

while (( $# )); do
  case "$1" in
    --cluster) clusters+=("${2:?--cluster needs a name}"); shift 2 ;;
    --all-clusters) ALL_CLUSTERS=true; shift ;;
    --talosctl) TALOSCTL="${2:?--talosctl needs a path}"; shift 2 ;;
    --builder) BUILDER="${2:?--builder needs a name}"; shift 2 ;;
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

# PIDs of qemu-system processes, by exact process name. The kernel cuts the
# name to 15 characters, so qemu-system-x86_64 shows as qemu-system-x86.
qemu_pids() {
  pgrep -x 'qemu-system-[a-z0-9_]+' || true
}

# Same bridge name as the QEMU provisioner gives the cluster network:
# "talos" and the first 8 hex digits of the SHA-256 of the network name.
bridge_name() {
  printf 'talos%s' "$(printf '%s' "$1" | sha256sum | cut -c1-8)"
}

remove_cluster() {
  local name="$1" dir pid pidfile cmdline
  local pids=()

  if [[ ! "${name}" =~ ^[A-Za-z0-9][A-Za-z0-9._-]*$ ]]; then
    echo "runner-cleanup: ${name} is not a valid cluster name" >&2
    return 1
  fi

  dir="${STATE_DIR}/${name}"

  if [[ -n "${TALOSCTL}" && -x "${TALOSCTL}" ]] && "${SUDO[@]}" test -d "${dir}"; then
    log "destroying cluster ${name} with ${TALOSCTL}"
    "${SUDO[@]}" env HOME=/root timeout 300 "${TALOSCTL}" cluster destroy \
      --provisioner qemu --name "${name}" --state "${STATE_DIR}" >/dev/null 2>&1 || true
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
  while IFS= read -r dir; do
    clusters+=("$(basename "${dir}")")
  done < <("${SUDO[@]}" find "${STATE_DIR}" -mindepth 1 -maxdepth 1 -type d 2>/dev/null || true)
fi

for name in ${clusters[@]+"${clusters[@]}"}; do
  remove_cluster "${name}" || true
done

if [[ "${ALL_CLUSTERS}" == true ]]; then
  # No job runs on the runner, so every QEMU process and cluster bridge is
  # left over from a job that did not clean up.
  mapfile -t leftover < <(for pid in $(qemu_pids); do is_foreign_pid "${pid}" && echo "${pid}"; done)
  if (( ${#leftover[@]} )); then
    stop_pids "${leftover[@]}"
  fi
  while IFS= read -r bridge; do
    remove_bridge "${bridge}"
  done < <(ip -o link show type bridge 2>/dev/null | awk -F': ' '{print $2}' | cut -d@ -f1 | grep -E '^talos[0-9a-f]{8}$' || true)

  for container in heimdall-e2e-registry heimdall-release-registry; do
    if docker container inspect "${container}" >/dev/null 2>&1; then
      log "removing container ${container}"
      docker rm -f -v "${container}" >/dev/null || true
    fi
  done

  "${SUDO[@]}" rm -rf /tmp/e2e
  "${SUDO[@]}" find /tmp -maxdepth 1 \( -name 'logs-*.tar.gz' -o -name 'support-*.zip' \) -type f -delete 2>/dev/null || true
fi

if command -v docker >/dev/null 2>&1; then
  builder_container="buildx_buildkit_${BUILDER}0"
  keep_mb=$(( KEEP_STORAGE_GB * 1024 ))

  # buildctl inside the builder container is the same version as the
  # daemon; buildx is the fallback when the container is not running.
  if [[ "$(docker container inspect -f '{{.State.Running}}' "${builder_container}" 2>/dev/null)" == true ]] && \
    docker exec "${builder_container}" buildctl prune --keep-storage "${keep_mb}" >/dev/null; then
    log "pruned the build cache of ${BUILDER} to ${KEEP_STORAGE_GB} GB"
  elif docker buildx inspect "${BUILDER}" >/dev/null 2>&1; then
    log "pruning the build cache of ${BUILDER} to ${KEEP_STORAGE_GB} GB with buildx"
    docker buildx prune --builder "${BUILDER}" --force --keep-storage "${KEEP_STORAGE_GB}gb" >/dev/null || \
      log "docker buildx prune failed for ${BUILDER}; the build cache is not pruned"
  else
    log "no builder ${BUILDER}; skipping the build cache"
  fi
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
