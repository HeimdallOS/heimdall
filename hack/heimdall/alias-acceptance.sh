#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
set -euo pipefail
umask 077
: "${ALIAS_WORK:?task directory required}"
: "${ALIAS_ASSETS:?candidate artifacts required}"
: "${ALIAS_INSTALLER:?candidate installer image required}"
export TALOSCONFIG="${ALIAS_WORK}/talosconfig"
export KUBECONFIG="${ALIAS_WORK}/kubeconfig"
export ALIAS_CLUSTER="w3-alias-${GITHUB_RUN_ID:-manual}"

boot_id() {
  talosctl get bootids -n "${worker}" -o 'jsonpath={.items[0].spec.bootID}' 2>/dev/null
}

exercise() {
  cd "${ALIAS_WORK}"
  socket="${ALIAS_WORK}/state/${ALIAS_CLUSTER}/${ALIAS_CLUSTER}-controlplane-1.sock"
  if (( ${#socket} >= 108 )); then
    echo "QEMU socket path is too long; use a shorter ALIAS_WORK: ${socket}" >&2
    return 1
  fi
  set -x
  talosctl cluster create dev --name "${ALIAS_CLUSTER}" \
    --state "${ALIAS_WORK}/state" --talosconfig "${TALOSCONFIG}" \
    --controlplanes 1 --workers 1 --cpus 2 --cpus-workers 2 \
    --memory 4096 --memory-workers 2048 --disk 8192 --disk-preallocate=false \
    --cidr 172.28.81.0/24 --with-uefi=false \
    --skip-injecting-config --with-apply-config \
    --cni-bin-path "${ALIAS_WORK}/cni/bin" --cni-conf-dir "${ALIAS_WORK}/cni/conf" \
    --cni-cache-dir "${ALIAS_WORK}/cni/cache" \
    --cni-bundle-url "${ALIAS_ASSETS}/talosctl-cni-bundle-amd64.tar.gz" \
    --config-patch "@${ALIAS_WORK}/discovery.yaml" \
    --registry-mirror '172.28.81.1:5007=http://172.28.81.1:5007' \
    --install-image "${ALIAS_INSTALLER}" \
    --vmlinuz-path "${ALIAS_ASSETS}/vmlinuz-amd64" --initrd-path "${ALIAS_ASSETS}/initramfs-amd64.xz"
  talosctl cluster show --name "${ALIAS_CLUSTER}" --state "${ALIAS_WORK}/state" --provisioner qemu
  set +x
  for attempt in $(seq 1 60); do
    if talosctl get nodeinfos -o json > "${ALIAS_WORK}/nodes.json" 2>/dev/null; then break; fi
    sleep 5
  done
  worker="$(python3 -c 'import json,sys; print(next(n["metadata"]["name"] for n in json.load(open(sys.argv[1]))["items"] if n["status"]["machineType"] == "worker"))' "${ALIAS_WORK}/nodes.json")"
  export worker
  set -x
  talosctl get nodeinfos
  talosctl config contexts
  talosctl services -n "${worker}"
  talosctl logs kubelet -n "${worker}" --tail 5
  talosctl etcd members
  set +x
  python3 - "${ALIAS_WORK}" "${worker}" <<'PY'
import os, sys, yaml
work, worker = sys.argv[1:]
docs = list(yaml.safe_load_all(open(work + '/worker.yaml')))
config = next(doc for doc in docs if isinstance(doc, dict) and 'machine' in doc)
config['machine'].setdefault('nodeLabels', {})['alias.heimdallos.dev/acceptance'] = 'verified'
with open(work + '/worker.yaml', 'w') as out:
    yaml.safe_dump_all(docs, out, sort_keys=False)
os.chmod(work + '/worker.yaml', 0o600)
PY
  set -x
  talosctl apply-config -n "${worker}" -f "${ALIAS_WORK}/worker.yaml" --mode no-reboot --dry-run
  talosctl apply-config -n "${worker}" -f "${ALIAS_WORK}/worker.yaml" --mode no-reboot
  set +x
  configured=false
  for attempt in $(seq 1 60); do
    if talosctl get nodelabelspecs -n "${worker}" -o json 2>/dev/null | python3 -c 'import json,sys; assert any(n["spec"].get("key") == "alias.heimdallos.dev/acceptance" and n["spec"].get("value") == "verified" for n in json.load(sys.stdin)["items"])'; then configured=true; break; fi
    sleep 2
  done
  test "${configured}" = true
  echo CONFIGURE_PASS
  before="$(boot_id)"
  test -n "${before}"
  set -x
  talosctl upgrade -n "${worker}" --image "${ALIAS_INSTALLER}" --reboot-mode powercycle
  set +x
  upgraded=false
  for attempt in $(seq 1 120); do
    after="$(boot_id || true)"
    if [[ -n "${after}" && "${after}" != "${before}" ]] && [[ "$(talosctl get nodeinfos -n "${worker}" -o 'jsonpath={.items[0].status.ready}' 2>/dev/null || true)" == true ]]; then upgraded=true; break; fi
    sleep 5
  done
  test "${upgraded}" = true
  echo UPGRADE_REBOOT_PASS
  set -x
  talosctl get nodeinfos
  upstream-talosctl -n 172.28.81.2 version
  upstream-talosctl -n 172.28.81.2 health --wait-timeout 5m
  upstream-talosctl -n 172.28.81.3 logs kubelet --tail 5
  echo UPSTREAM_GRPC_PASS
  talosctl reset -n "${worker}" --confirm-node-name "${worker}" --dry-run
  if talosctl reset -n "${worker}"; then exit 1; fi
  talosctl reset -n "${worker}" --confirm-node-name "${worker}" --graceful=false --reboot
  set +x
  reset=false
  for attempt in $(seq 1 90); do
    if upstream-talosctl -n 172.28.81.3 version --insecure >/dev/null 2>&1; then reset=true; break; fi
    sleep 5
  done
  test "${reset}" = true
  echo RESET_MAINTENANCE_PASS
  set -x
  talosctl cluster destroy --name "${ALIAS_CLUSTER}" --state "${ALIAS_WORK}/state" --provisioner qemu
  echo ALIAS_CORE_PASS
}

if [[ "${1:-}" == --run ]]; then exercise; exit; fi
mkdir -p "${ALIAS_WORK}/recordings"
printf 'context: ""\ncontexts: {}\n' > "${TALOSCONFIG}"
printf 'apiVersion: v1\nkind: Config\nclusters: []\ncontexts: []\nusers: []\ncurrent-context: ""\n' > "${KUBECONFIG}"
cat > "${ALIAS_WORK}/discovery.yaml" <<'EOF'
apiVersion: v1alpha1
kind: DiscoveryServiceConfig
name: default
$patch: delete
EOF
cleanup() {
  result=$?
  trap - EXIT
  if [[ "${result}" -ne 0 ]]; then
    for log in "${ALIAS_WORK}/state/${ALIAS_CLUSTER}"/*.log; do
      [[ -f "${log}" ]] || continue
      tail -n 300 "${log}" > "${ALIAS_WORK}/recordings/$(basename "${log}")"
    done
  fi
  if [[ -d "${ALIAS_WORK}/state/${ALIAS_CLUSTER}" ]]; then
    if ! timeout 120 heimdall-qemu cluster destroy --name "${ALIAS_CLUSTER}" --state "${ALIAS_WORK}/state" --provisioner qemu; then
      touch "${ALIAS_WORK}/cleanup-failed"
      echo "::error::Preserve ${ALIAS_WORK}/state to clean up ${ALIAS_CLUSTER}" >&2
      exit 1
    fi
  fi
  exit "${result}"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
export ALIAS_SCRIPT="$(realpath "$0")"
python3 -m asciinema rec --overwrite --idle-time-limit 2 \
  --command 'bash "$ALIAS_SCRIPT" --run; printf "%s\n" "$?" > "$ALIAS_WORK/recordings/exit-status"' \
  "${ALIAS_WORK}/recordings/alias-first-cluster.cast"
test "$(cat "${ALIAS_WORK}/recordings/exit-status")" = 0
