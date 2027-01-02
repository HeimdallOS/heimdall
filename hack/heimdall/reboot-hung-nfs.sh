#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
#
# Reboots a worker whose pod writes to a hard NFS mount while the NFS server
# is unreachable, and measures how long the node takes to come back. This is
# the live check of the shutdown deadline (ShutdownConfig): the NFS case of the
# scenario lifecycle.reboot-hung-mount in docs/testing/scenario-catalog.md.
#
# The NFS server is rclone on the runner host, bound to the gateway of the
# cluster network. A busybox pod on the worker writes 64 MiB files to it in a
# loop. The server is made unreachable with iptables while writes are in
# flight (Writeback > 0 in /proc/meminfo of the worker), then the worker is
# rebooted. The script watches the boot ID of the worker every 5 seconds, up
# to CAP_SECONDS; at the cap it records where the reboot is stuck, unblocks
# the server and watches for 5 more minutes.
#
# Runs as root on a runner with KVM. Environment:
#   W                 work directory (short path: QEMU socket paths are limited)
#   NAME              cluster name
#   NET               first three octets of the cluster network, e.g. 10.5.30
#   TALOSCTL          talosctl binary of the version under test
#   VMLINUZ INITRAMFS kernel and initramfs of the version under test
#   INSTALLER         installer image of the version under test
#   CNI_BUNDLE_URL    URL or path of the CNI bundle for the QEMU provisioner
#   REGISTRY_MIRROR   optional host:port of a plain HTTP registry that holds INSTALLER
#   SHUTDOWN_TIMEOUT  optional ShutdownConfig timeout for the worker, e.g. 3m;
#                     empty leaves the document out, so the default applies
#   EXPECT_BACK_WITHIN optional: fail unless the worker is back within this
#                     many seconds after the reboot request
#   CAP_SECONDS       how long to wait for the worker (default 1200)
#   LABEL             name of this run in the artifacts (default: NAME)
#   RECORD            1 records the run with asciinema and converts it to a GIF
#
# Results go to ${W}/artifacts: summary.txt (result, timings, the stuck phase
# and the deadline report), timeline.txt, the console log of every node,
# key-lines.txt, and with RECORD=1 <LABEL>.cast and <LABEL>.gif.

set -euo pipefail

: "${W:?}" "${NAME:?}" "${NET:?}" "${TALOSCTL:?}" "${VMLINUZ:?}" "${INITRAMFS:?}" "${INSTALLER:?}" "${CNI_BUNDLE_URL:?}"

LABEL="${LABEL:-${NAME}}"
CAP="${CAP_SECONDS:-1200}"
ART="${W}/artifacts"
STATE="${W}/.talos/clusters/${NAME}"
GW="${NET}.1"
CP="${NET}.2"
WK="${NET}.3"
WK_NAME="${NAME}-worker-1"
PORT=20490

mkdir -p "${ART}" "${W}/bin"

export HOME="${W}"
export PATH="${W}/bin:${PATH}"

log() {
  printf '[%s] %s\n' "$(date -u +%H:%M:%S)" "$*" | tee -a "${ART}/timeline.txt"
}

fetch() {
  curl -fsSL --retry 5 --retry-all-errors --retry-delay 5 -o "$2" "$1"
}

# The recording tools: asciinema 2.4.0 is pure Python and runs from the wheel;
# agg renders the GIF with a font shipped next to it, as the runner has none.
install_recorder() {
  [[ -x "${W}/bin/agg" ]] && return

  fetch https://files.pythonhosted.org/packages/55/72/d79812aa210d411f7659fde4bbb1d5ef0e80950ff70f98bfdc57e12787dc/asciinema-2.4.0-py3-none-any.whl "${W}/asciinema.whl"
  echo "249ccf108509d643ddaf38979dac48c99e9e251f597173d8553a30d7a6423104  ${W}/asciinema.whl" | sha256sum -c --quiet
  python3 -m zipfile -e "${W}/asciinema.whl" "${W}/asciinema"
  fetch https://github.com/asciinema/agg/releases/download/v1.9.0/agg-x86_64-unknown-linux-musl "${W}/bin/agg"
  chmod +x "${W}/bin/agg"
  fetch https://github.com/dejavu-fonts/dejavu-fonts/releases/download/version_2_37/dejavu-fonts-ttf-2.37.tar.bz2 "${W}/fonts.tar.bz2"
  mkdir -p "${W}/fonts"
  python3 - "${W}/fonts.tar.bz2" "${W}/fonts" <<'PY'
import sys, tarfile, pathlib
with tarfile.open(sys.argv[1], "r:bz2") as t:
    for m in t.getmembers():
        if m.name.endswith("DejaVuSansMono.ttf") or m.name.endswith("DejaVuSansMono-Bold.ttf"):
            m.name = pathlib.Path(m.name).name
            t.extract(m, sys.argv[2])
PY
}

# With RECORD=1 the script runs itself again inside asciinema, so that the
# recording shows every command and its output as they happened.
if [[ "${RECORD:-0}" == 1 && -z "${REBOOT_HUNG_NFS_RECORDING:-}" ]]; then
  install_recorder
  status=0
  REBOOT_HUNG_NFS_RECORDING=1 TERM=xterm-256color PYTHONPATH="${W}/asciinema" \
    python3 -m asciinema rec --overwrite --quiet --cols 160 --rows 40 \
    --title "Reboot with an unreachable NFS server: ${LABEL}" \
    -c "bash $(printf '%q' "$(readlink -f "$0")")" "${ART}/${LABEL}.cast" || status=$?
  # Every frame is kept; only pauses longer than 3 seconds are shortened.
  agg --font-dir "${W}/fonts" --font-family "DejaVu Sans Mono" --font-size 14 \
    --idle-time-limit 3 --last-frame-duration 10 \
    "${ART}/${LABEL}.cast" "${ART}/${LABEL}.gif" >"${ART}/agg.log" 2>&1 || log "agg failed: $(tail -n 3 "${ART}/agg.log")"
  # The verdict is in summary.txt; asciinema does not pass the exit status on.
  if [[ -f "${ART}/summary.txt" ]] && grep -q '^verdict=pass$' "${ART}/summary.txt"; then
    exit 0
  fi
  exit "$(( status == 0 ? 1 : status ))"
fi

# Prints a command as an operator would type it, then runs it.
show() {
  printf '\033[1;32m$\033[0m %s\n' "$*"
  "$@"
}

talosctl() { "${TALOSCTL}" "$@"; }

RCLONE_PID=""
CONSOLE_PID=""

unblock() {
  while iptables -D INPUT -s "${WK}" -p tcp --dport "${PORT}" -j DROP 2>/dev/null; do :; done
  while iptables -D OUTPUT -d "${WK}" -p tcp --sport "${PORT}" -j DROP 2>/dev/null; do :; done
}

cleanup() {
  set +e
  [[ -n "${CONSOLE_PID}" ]] && kill -- "-${CONSOLE_PID}" 2>/dev/null
  unblock
  [[ -n "${RCLONE_PID}" ]] && kill "${RCLONE_PID}" 2>/dev/null
  cp "${STATE}"/*.log "${ART}/" 2>/dev/null
  "${TALOSCTL}" cluster destroy --name "${NAME}" --provisioner qemu >/dev/null 2>&1
}
trap cleanup EXIT

boot_id() {
  timeout 10 "${TALOSCTL}" -n "${WK}" read /proc/sys/kernel/random/boot_id 2>/dev/null | tr -d '[:space:]' || true
}

stage() {
  timeout 10 "${TALOSCTL}" -n "${WK}" get machinestatus -o yaml 2>/dev/null | awk '/^ *stage:/ {print $2; exit}' || true
}

memdirty() {
  "${TALOSCTL}" -n "${WK}" read /proc/meminfo 2>/dev/null | grep -E '^(Dirty|Writeback|NFS_Unstable):' | tr -s ' ' | paste -sd ' ' || true
}

writeback_kb() {
  "${TALOSCTL}" -n "${WK}" read /proc/meminfo 2>/dev/null | awk '/^Writeback:/ {print $2}'
}

# --- the cluster ---------------------------------------------------------

patches=()

if [[ -n "${REGISTRY_MIRROR:-}" ]]; then
  cat >"${W}/registry.yaml" <<EOF
machine:
  registries:
    mirrors:
      ${REGISTRY_MIRROR}:
        endpoints:
          - http://${REGISTRY_MIRROR}
EOF
  patches+=(--config-patch "@${W}/registry.yaml")
fi

if [[ -n "${SHUTDOWN_TIMEOUT:-}" ]]; then
  cat >"${W}/shutdown.yaml" <<EOF
apiVersion: v1alpha1
kind: ShutdownConfig
timeout: ${SHUTDOWN_TIMEOUT}
EOF
fi

log "talosctl client: $("${TALOSCTL}" version --client --short 2>/dev/null | tail -n 1)"
log "creating cluster ${NAME} on ${NET}.0/24 from ${INSTALLER}, shutdown timeout: ${SHUTDOWN_TIMEOUT:-default}"

"${TALOSCTL}" cluster create dev \
  --name "${NAME}" \
  --controlplanes 1 \
  --workers 1 \
  --cidr "${NET}.0/24" \
  --cpus 2 --cpus-workers 2 \
  --memory 4096 --memory-workers 4096 \
  --disk 12288 \
  --disk-preallocate=false \
  --with-uefi=false \
  --install-image "${INSTALLER}" \
  --vmlinuz-path "${VMLINUZ}" \
  --initrd-path "${INITRAMFS}" \
  --cni-bundle-url "${CNI_BUNDLE_URL}" \
  "${patches[@]}" \
  --wait-timeout 25m >"${ART}/cluster-create.txt" 2>&1 || { tail -n 40 "${ART}/cluster-create.txt"; exit 1; }
tail -n 12 "${ART}/cluster-create.txt"

export TALOSCONFIG="${W}/.talos/config"
"${TALOSCTL}" -n "${CP}" kubeconfig "${W}/kubeconfig" --force >/dev/null
export KUBECONFIG="${W}/kubeconfig"

show talosctl -n "${CP},${WK}" version --short 2>&1 | tee "${ART}/version.txt"
show kubectl get nodes -o wide 2>&1 | tee "${ART}/nodes.txt"

# The timeout is set on the running worker, as an operator would set it; the
# deadline reads it when the reboot starts.
if [[ -n "${SHUTDOWN_TIMEOUT:-}" ]]; then
  show cat "${W}/shutdown.yaml"
  show talosctl -n "${WK}" patch machineconfig --mode=no-reboot --patch "@${W}/shutdown.yaml"
fi

# --- the NFS server and the writer ---------------------------------------

if ! command -v rclone >/dev/null; then
  fetch https://downloads.rclone.org/v1.76.1/rclone-v1.76.1-linux-amd64.zip "${W}/rclone.zip"
  python3 -m zipfile -e "${W}/rclone.zip" "${W}/rclone-unzip"
  install -m 0755 "${W}"/rclone-unzip/rclone-*/rclone "${W}/bin/rclone"
fi
log "NFS server: $(rclone version | head -n 1) on ${GW}:${PORT}"

mkdir -p "${W}/export"
rclone serve nfs "${W}/export" --addr "${GW}:${PORT}" --vfs-cache-mode writes >"${ART}/rclone.log" 2>&1 &
RCLONE_PID=$!
sleep 3

cat >"${W}/nfs.yaml" <<EOF
apiVersion: v1
kind: PersistentVolume
metadata:
  name: nfs-pv
spec:
  capacity:
    storage: 1Gi
  accessModes: [ReadWriteMany]
  persistentVolumeReclaimPolicy: Retain
  storageClassName: ""
  mountOptions: [vers=3, proto=tcp, port=${PORT}, mountport=${PORT}, nolock, hard, timeo=100, retrans=2]
  nfs:
    server: ${GW}
    path: /
---
apiVersion: v1
kind: PersistentVolumeClaim
metadata:
  name: nfs-pvc
spec:
  accessModes: [ReadWriteMany]
  storageClassName: ""
  volumeName: nfs-pv
  resources:
    requests:
      storage: 1Gi
---
apiVersion: v1
kind: Pod
metadata:
  name: writer
spec:
  nodeName: ${WK_NAME}
  terminationGracePeriodSeconds: 30
  containers:
    - name: writer
      image: docker.io/library/busybox:1.36
      command:
        - sh
        - -c
        - 'i=0; while true; do dd if=/dev/urandom of=/data/f\$((i % 4)) bs=1M count=64 2>/dev/null; i=\$((i + 1)); echo "wrote chunk \$i"; done'
      volumeMounts:
        - name: data
          mountPath: /data
  volumes:
    - name: data
      persistentVolumeClaim:
        claimName: nfs-pvc
EOF

show kubectl apply -f "${W}/nfs.yaml"
show kubectl wait pod/writer --for=condition=Ready --timeout=10m
sleep 20
show kubectl logs writer --tail=3
show talosctl -n "${WK}" read /proc/mounts | grep -E ' nfs4? ' | tee "${ART}/nfs-mounts.txt"
log "meminfo before the block: $(memdirty)"

OLD_BOOT="$(boot_id)"
log "worker boot ID before the reboot: ${OLD_BOOT}"

# The check needs writes in flight when the server disappears: Writeback > 0
# after the block. If the client flushed everything just before the DROP,
# re-arm: unblock, let the writer dirty more pages, and block again.
armed=false
for attempt in 1 2 3 4 5 6; do
  show iptables -I INPUT -s "${WK}" -p tcp --dport "${PORT}" -j DROP
  show iptables -I OUTPUT -d "${WK}" -p tcp --sport "${PORT}" -j DROP
  log "attempt ${attempt}: the NFS server is unreachable from the worker; waiting 30 s"
  sleep 30
  log "attempt ${attempt}: meminfo after the block: $(memdirty)"
  if (( $(writeback_kb || echo 0) > 0 )); then
    armed=true
    break
  fi
  unblock
  log "attempt ${attempt}: Writeback is 0, nothing is in flight; unblocking and trying again"
  sleep 20
done

if [[ "${armed}" != true ]]; then
  log "could not catch writes in flight after 6 attempts"
  printf 'label=%s\nresult=NOT-ARMED\nverdict=fail\n' "${LABEL}" >"${ART}/summary.txt"
  exit 1
fi

# --- the reboot ----------------------------------------------------------

# The console log of the QEMU machine keeps the messages of the old boot,
# which `talosctl dmesg` loses once the node reboots.
CONSOLE="${STATE}/${WK_NAME}.log"
console_from=$(( $(wc -l <"${CONSOLE}") + 1 ))
# The pipeline runs in a session of its own, so that stopping it stops all of
# its processes and none of them keeps the terminal of the recording open.
# shellcheck disable=SC2016 # the arguments expand in the inner shell
setsid bash -c 'tail -n +"$1" -F "$2" 2>/dev/null \
  | grep --line-buffered -E "reboot sequence|shutdown deadline|phase [a-zA-Z]+ \([0-9]+/[0-9]+\)|task [a-zA-Z]+ \([0-9]+/[0-9]+\): (done|starting|failed)|Sending SIGKILL|nfs: server|lazily detaching|with force" \
  | sed -u "s/^/    console: /"' _ "${console_from}" "${CONSOLE}" &
CONSOLE_PID=$!

T0=$(date +%s)
if [[ "${TEST_REBOOT_INTERRUPTS:-0}" == 1 ]]; then
  python3 hack/heimdall/reboot-interrupt.py "${TALOSCTL}" "${WK}"
else
  show talosctl -n "${WK}" reboot --wait=false
fi

RESULT=HUNG
BACK=""
READY=""
last_report=-30

while :; do
  el=$(( $(date +%s) - T0 ))
  (( el > CAP )) && break

  bid="$(boot_id)"

  if [[ -n "${bid}" && "${bid}" != "${OLD_BOOT}" ]]; then
    BACK=${el}
    RESULT=BACK
    log "t+${el}s the worker answers with a new boot ID ${bid}"
    break
  fi

  if (( el - last_report >= 30 )); then
    last_report=${el}
    if [[ -n "${bid}" ]]; then
      log "t+${el}s the API answers on the old boot, stage=$(stage)"
    else
      log "t+${el}s the API does not answer"
    fi
  fi

  sleep 5
done

STUCK=""

if [[ "${RESULT}" == BACK ]]; then
  left=$(( CAP - BACK ))
  (( left < 60 )) && left=60
  if kubectl wait "node/${WK_NAME}" --for=condition=Ready --timeout="${left}s" >/dev/null 2>&1; then
    READY=$(( $(date +%s) - T0 ))
    log "t+${READY}s node ${WK_NAME} is Ready"
  fi
else
  log "t+${CAP}s cap reached: the worker is still on the old boot, stage=$(stage)"
  "${TALOSCTL}" -n "${WK}" dmesg >"${ART}/dmesg-at-cap.log" 2>&1 || true
  phase="$(grep -E '\[talos\] phase .*tasks' "${ART}/dmesg-at-cap.log" | tail -n 1 | sed 's/.*\[talos\] //')"
  task="$(grep -E '\[talos\] (task .*starting|service\[)' "${ART}/dmesg-at-cap.log" | tail -n 1 | sed 's/.*\[talos\] //')"
  STUCK="${phase}; last task/service line: ${task}"
  log "stuck in: ${STUCK}"
  "${TALOSCTL}" -n "${WK}" read /proc/1/stack >"${ART}/machined-stack-at-cap.txt" 2>&1 || true
  "${TALOSCTL}" -n "${WK}" processes >"${ART}/processes-at-cap.txt" 2>&1 || true

  unblock
  log "unblocked the NFS server after the cap; watching for 5 more minutes"
  T1=$(date +%s)
  while (( $(date +%s) - T1 < 300 )); do
    bid="$(boot_id)"
    if [[ -n "${bid}" && "${bid}" != "${OLD_BOOT}" ]]; then
      log "t+$(( $(date +%s) - T0 ))s the worker came back $(( $(date +%s) - T1 ))s after the server was unblocked"
      break
    fi
    sleep 5
  done
fi

sleep 2
kill -- "-${CONSOLE_PID}" 2>/dev/null || true
CONSOLE_PID=""
cp "${STATE}"/*.log "${ART}/" 2>/dev/null || true

tail -n +"${console_from}" "${CONSOLE}" >"${ART}/console-reboot-worker.log" 2>/dev/null || true
grep -aE 'reboot sequence|shutdown deadline|phase |task |service\[|nfs: server|umount|unmount|lazily|force' \
  "${ART}/console-reboot-worker.log" | grep -av 'kubelet\[' | head -n 400 >"${ART}/key-lines.txt" || true

# The report of the shutdown deadline, if it fired: the phase and the task
# the node was stuck in when the timeout passed.
DEADLINE_LINE="$(grep -aE 'shutdown deadline: the reboot sequence did not stop the node' "${ART}/console-reboot-worker.log" | head -n 1 | sed 's/.*shutdown deadline: /shutdown deadline: /' || true)"
[[ -z "${STUCK}" && -n "${DEADLINE_LINE}" ]] && STUCK="${DEADLINE_LINE#*still running: }"

VERDICT=pass
REASON="no expectation set"

if [[ -n "${EXPECT_BACK_WITHIN:-}" ]]; then
  if [[ "${RESULT}" == BACK ]] && (( BACK <= EXPECT_BACK_WITHIN )); then
    REASON="back after ${BACK}s, within ${EXPECT_BACK_WITHIN}s"
  else
    VERDICT=fail
    REASON="not back within ${EXPECT_BACK_WITHIN}s (result ${RESULT}${BACK:+, back after ${BACK}s})"
  fi

  # A deadline that fired must name what the node was waiting for.
  if [[ -n "${DEADLINE_LINE}" && "${DEADLINE_LINE}" != *'phase "'* ]]; then
    VERDICT=fail
    REASON="${REASON}; the deadline report names no phase"
  fi
fi

cat >"${ART}/summary.txt" <<EOF
label=${LABEL}
installer=${INSTALLER}
shutdown_timeout=${SHUTDOWN_TIMEOUT:-default}
result=${RESULT}
back_seconds=${BACK}
ready_seconds=${READY}
cap_seconds=${CAP}
stuck=${STUCK}
deadline_report=${DEADLINE_LINE}
verdict=${VERDICT}
reason=${REASON}
EOF

echo
show cat "${ART}/summary.txt"

[[ "${VERDICT}" == pass ]]
