#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
#
# Boots the QEMU cluster of one release line of the security stand, or keeps
# the one that is already running and healthy. Runs as root, because the QEMU
# provisioner needs it.
#
# Usage: tests/redteam/stand/up.sh <line>
#
# Environment:
#   TALOSCTL    talosctl built from the commit under test (required)
#   CNI_BUNDLE  CNI bundle for the provisioner, built with it (required)
#   STAND_ROOT  where clusters keep their state, /var/lib/heimdall-redteam/stand
#
# The result is $STAND_ROOT/<line>/: stand.json describes the nodes for the
# attacks, attach.yaml describes the cluster for the scenario runner, and
# creds/ holds the admin talosconfig and kubeconfig. Only root reads creds/.

set -euo pipefail

LINE="${1:?usage: up.sh <line>}"
: "${TALOSCTL:?TALOSCTL must point at talosctl built from the commit under test}"
: "${CNI_BUNDLE:?CNI_BUNDLE must point at the CNI bundle built with talosctl}"
STAND_ROOT="${STAND_ROOT:-/var/lib/heimdall-redteam/stand}"
HERE="$(cd "$(dirname "$0")/.." && pwd)"

eval "$(python3 "${HERE}/lines.py" env "${LINE}")"
if [[ -n "${RELEASE_TAG:-}" ]]; then
  [[ "${LINE_UPSTREAM}" == false && "${RELEASE_TAG}" =~ ^v[0-9]+\.[0-9]+\.[0-9]+-[A-Za-z0-9.-]+$ ]] || exit 1
  LINE_IMAGER="ghcr.io/heimdallos/imager:${RELEASE_TAG}"
  LINE_INSTALLER="ghcr.io/heimdallos/installer:${RELEASE_TAG}"
fi

dir="${STAND_ROOT}/${LINE}"
cluster="redteam-${LINE//./-}"
gateway="${LINE_CIDR%.*}.1"
controlplane="${LINE_CIDR%.*}.2"
worker="${LINE_CIDR%.*}.3"
admin=(--talosconfig "${dir}/creds/admin.talosconfig")

mkdir -p "${dir}/assets" "${dir}/creds"
chmod 700 "${STAND_ROOT}" "${dir}" "${dir}/creds"

healthy() {
  [[ -s "${dir}/stand.json" ]] &&
    python3 -c 'import json,sys; s=json.load(open(sys.argv[1])); sys.exit(s.get("imager") != sys.argv[2] or s.get("installer") != sys.argv[3])' \
      "${dir}/stand.json" "${LINE_IMAGER}" "${LINE_INSTALLER}" &&
    "${TALOSCTL}" "${admin[@]}" -e "${controlplane}" -n "${controlplane}" health \
      --wait-timeout 2m --control-plane-nodes "${controlplane}" --worker-nodes "${worker}" >/dev/null 2>&1
}

if healthy; then
  echo "stand ${LINE}: cluster ${cluster} is up, keeping it"
  exit 0
fi

echo "stand ${LINE}: booting cluster ${cluster} from ${LINE_INSTALLER:-${LINE_IMAGER}}"
"${TALOSCTL}" cluster destroy --provisioner qemu --name "${cluster}" --state "${dir}/clusters" >/dev/null 2>&1 || true
rm -rf "${dir}/clusters" "${dir}/stand.json" "${dir}/creds/"*

# The kernel and the initramfs of the first boot come from the line's imager;
# after the install the node boots what the installer wrote to its disk.
rm -rf "${dir}/assets/"*
for kind in kernel initramfs; do
  docker run --rm -v "${dir}/assets:/out" "${LINE_IMAGER}" metal --output-kind "${kind}" >/dev/null
done
# The imager compresses each asset with zstd; QEMU boots the plain file.
for packed in "${dir}/assets/"*.zst; do
  [[ -e "${packed}" ]] && zstd -d -q -f --rm "${packed}"
done
kernel="$(find "${dir}/assets" -maxdepth 1 \( -name 'kernel-*' -o -name 'vmlinuz*' \) ! -name '*.zst' | head -n 1)"
initramfs="$(find "${dir}/assets" -maxdepth 1 -name 'initramfs-*' ! -name '*.zst' | head -n 1)"
if [[ -z "${kernel}" || -z "${initramfs}" ]]; then
  echo "stand ${LINE}: the imager ${LINE_IMAGER} wrote no kernel or initramfs: $(ls "${dir}/assets")" >&2
  exit 1
fi

patches=()
install_image="${LINE_INSTALLER}"
if [[ -z "${install_image}" ]]; then
  # The line publishes no installer image: build it from the imager and the
  # installer-base image of the same release, and serve it from a registry on
  # the runner, which the nodes reach through the cluster bridge.
  tag="${LINE_IMAGER##*:}"
  docker run --rm -v "${dir}/assets:/out" "${LINE_IMAGER}" installer \
    --base-installer-image "${LINE_IMAGER/\/imager:/\/installer-base:}" >/dev/null
  # Other jobs on the runner start registries of their own, so this one
  # takes whatever port is free and keeps it while it runs.
  if [[ "$(docker inspect -f '{{.State.Running}}' heimdall-redteam-registry 2>/dev/null)" != "true" ]]; then
    docker rm -f heimdall-redteam-registry >/dev/null 2>&1 || true
    docker run -d --restart always --name heimdall-redteam-registry -p "0.0.0.0::5000" registry:2 >/dev/null
  fi
  REGISTRY_PORT="$(docker port heimdall-redteam-registry 5000/tcp | head -n 1 | sed 's/.*://')"
  crane push --insecure "${dir}/assets/installer-amd64.tar" "127.0.0.1:${REGISTRY_PORT}/redteam/installer:${tag}" >/dev/null
  install_image="${gateway}:${REGISTRY_PORT}/redteam/installer:${tag}"
  cat > "${dir}/assets/registry-patch.yaml" <<PATCH
machine:
  registries:
    mirrors:
      ${gateway}:${REGISTRY_PORT}:
        endpoints:
          - http://${gateway}:${REGISTRY_PORT}
PATCH
  patches+=(--config-patch "@${dir}/assets/registry-patch.yaml")
fi

# A cluster that does not come up shows the end of each node's console; the
# consoles hold boot messages only, nothing the attacks found.
show_consoles() {
  for log in "${dir}/clusters/${cluster}"/*.log; do
    [[ -f "${log}" ]] || continue
    echo "--- ${log##*/}"
    tail -n 40 "${log}"
  done
}
trap 'show_consoles' ERR

# SeaBIOS instead of OVMF: under nested virtualisation on our runners OVMF
# stops before the kernel in about half of the boots.
"${TALOSCTL}" cluster create \
  "${admin[@]}" \
  --provisioner qemu \
  --name "${cluster}" \
  --state "${dir}/clusters" \
  --talos-version "v${LINE_TALOS_VERSION}" \
  --kubernetes-version "${LINE_KUBERNETES_VERSION}" \
  --install-image "${install_image}" \
  --vmlinuz-path "${kernel}" \
  --initrd-path "${initramfs}" \
  --cni-bundle-url "${CNI_BUNDLE}" \
  --cidr "${LINE_CIDR}" \
  --controlplanes 1 \
  --workers 1 \
  --cpus 2 \
  --cpus-workers 2 \
  --memory 4096 \
  --memory-workers 3072 \
  --disk 12288 \
  --mtu 1430 \
  --with-uefi=false \
  --skip-kubeconfig \
  "${patches[@]}"

trap - ERR

"${TALOSCTL}" "${admin[@]}" -e "${controlplane}" -n "${controlplane}" kubeconfig --force "${dir}/creds/admin.kubeconfig"

cat > "${dir}/stand.json" <<JSON
{
  "line": "${LINE}",
  "imager": "${LINE_IMAGER}",
  "installer": "${LINE_INSTALLER}",
  "cluster": "${cluster}",
  "controlplanes": ["${controlplane}"],
  "workers": ["${worker}"],
  "cidr": "${LINE_CIDR}",
  "upstream": ${LINE_UPSTREAM}
}
JSON
# The attach file of the scenario runner (tests/scenarios/runner), so that
# fault-injection scenarios run on the same cluster while it is attacked.
cat > "${dir}/attach.yaml" <<YAML
talosconfig: ${dir}/creds/admin.talosconfig
kubeconfig: ${dir}/creds/admin.kubeconfig
qemu:
  state: ${dir}/clusters
  name: ${cluster}
YAML
echo "stand ${LINE}: cluster ${cluster} is up"
