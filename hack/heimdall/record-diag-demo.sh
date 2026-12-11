#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
#
# Records the talosctl diag commands against the QEMU cluster of an e2e run, for
# the network diagnostics how-to on the website. hack/test/e2e-qemu.sh runs it
# after the integration tests when WITH_TEST points at it; the casts land in
# ${DIAG_DEMO_OUT}.
#
# Every command is typed and run for real: the recordings are the output of the
# cluster the run created.

set -euo pipefail

: "${TALOSCTL:?TALOSCTL must point at the talosctl binary of the run}"
: "${TALOSCONFIG:?TALOSCONFIG must point at the client configuration of the cluster}"

OUT="${DIAG_DEMO_OUT:-/tmp/diag-demo}"
VENV="${OUT}/venv"

mkdir -p "${OUT}"

if [[ ! -x "${VENV}/bin/asciinema" ]]; then
  python3 -m venv "${VENV}"
  "${VENV}/bin/pip" install --quiet asciinema==2.4.0
fi

# The recordings show "talosctl", the name the reader types.
BIN="${OUT}/bin"
mkdir -p "${BIN}"
ln -sf "$(realpath "${TALOSCTL}")" "${BIN}/talosctl"

# The cluster of e2e-qemu: the control plane is .2 and the worker is .3 of 172.20.1.0/24.
CONTROL_PLANE="172.20.1.2"
WORKER="172.20.1.3"

# The link that holds the address of the worker, for the --interface example.
IFACE="$("${TALOSCTL}" -n "${WORKER}" get addresses -o json |
  jq -r --arg prefix "${WORKER}/" 'select(.spec.address | startswith($prefix)) | .spec.linkName' | head -n 1)"

steps="${OUT}/steps.sh"

cat > "${steps}" <<'EOF'
#!/usr/bin/env bash
# Prints every command as if typed, then runs it.
run() {
  printf '\033[1;32m$\033[0m '
  local text="$*" i
  for ((i = 0; i < ${#text}; i++)); do
    printf '%s' "${text:i:1}"
    sleep 0.03
  done
  printf '\n'
  eval "$@" || true
  sleep 1.5
}
EOF

record() {
  local name="$1" script="$2"

  cat "${steps}" > "${OUT}/${name}.sh"
  printf '%s\n' "${script}" >> "${OUT}/${name}.sh"

  PATH="${BIN}:${PATH}" TALOSCONFIG="${TALOSCONFIG}" TERM=xterm-256color \
    "${VENV}/bin/asciinema" rec --overwrite --quiet --cols 110 --rows 32 \
    --command "bash ${OUT}/${name}.sh" "${OUT}/${name}.cast"
}

record ping "
run talosctl -n ${WORKER} get addresses
run talosctl -n ${WORKER} diag ping ${CONTROL_PLANE}
run talosctl -n ${WORKER} diag ping --count 3 --interval 200ms --interface ${IFACE} 1.1.1.1
run talosctl -n ${WORKER} diag ping --count 2 172.20.1.99
"

record traceroute "
run talosctl -n ${WORKER} diag traceroute --max-hops 8 1.1.1.1
run talosctl -n ${WORKER} diag traceroute --icmp --max-hops 8 1.1.1.1
"

record resolve "
run talosctl -n ${WORKER} get resolvers
run talosctl -n ${WORKER} diag resolve registry.k8s.io
run talosctl -n ${WORKER} diag resolve --all --type A registry.k8s.io
run talosctl -n ${WORKER} diag resolve --type MX no-such-name.heimdallos.invalid
"

record http "
run talosctl -n ${WORKER} diag http https://registry.k8s.io/v2/
run talosctl -n ${WORKER} diag http https://${CONTROL_PLANE}:6443/version
run talosctl -n ${WORKER} diag http --insecure https://${CONTROL_PLANE}:6443/version
run talosctl -n ${WORKER} diag http tcp://${CONTROL_PLANE}:2379
"

# Show what a node says to a client without the operator role.
record rbac "
run talosctl -n ${CONTROL_PLANE} config new --roles os:reader ${OUT}/reader.talosconfig
run talosctl --talosconfig ${OUT}/reader.talosconfig -e ${CONTROL_PLANE} -n ${WORKER} diag ping ${CONTROL_PLANE}
"

ls -l "${OUT}"/*.cast
