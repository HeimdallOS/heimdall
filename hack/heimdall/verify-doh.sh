#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
#
# TEMPORARY (branch test/verify-jens, not for merge): live check of #136.
#
# Points host DNS of the first control plane node at a DoH upstream, keeps
# queries flowing through 127.0.0.53 from a host-network pod, switches the
# name servers to another DoH upstream and measures how long the node keeps
# an established TCP connection to the old upstream on port 443. Then it
# switches back and measures the same for the second upstream.
#
# Usage: hack/heimdall/verify-doh.sh [label]   (records /tmp/e2e/doh/<label>.cast)
# Environment: TALOSCONFIG, KUBECONFIG, KUBECTL, TALOSCTL_BIN, DOH_LIMIT (seconds, default 10)

set -euo pipefail

LABEL="${1:-fixed}"
MODE="${2:-record}"
OUTDIR=/tmp/e2e/doh
TALOSCTL="${TALOSCTL_BIN:-${PWD}/_out/talosctl-linux-amd64}"
KUBECTL="${KUBECTL:-kubectl}"
LIMIT="${DOH_LIMIT:-10}"
WATCH=120

mkdir -p "${OUTDIR}"

if [[ "${MODE}" == record ]]; then
  rm -f "${OUTDIR}/${LABEL}.verdict"
  asciinema rec --quiet --overwrite --cols 140 --rows 45 \
    --command "bash ${BASH_SOURCE[0]} ${LABEL} run" "${OUTDIR}/${LABEL}.cast" || true
  cat "${OUTDIR}/${LABEL}.verdict" 2>/dev/null || echo "NO VERDICT"
  grep -q '^PASS' "${OUTDIR}/${LABEL}.verdict" 2>/dev/null
  exit
fi

exec > >(tee -a "${OUTDIR}/${LABEL}.log") 2>&1

work="$(mktemp -d)"
NODE="$("${KUBECTL}" get nodes -l node-role.kubernetes.io/control-plane -o jsonpath='{.items[0].status.addresses[?(@.type=="InternalIP")].address}')"
NODENAME="$("${KUBECTL}" get nodes -l node-role.kubernetes.io/control-plane -o jsonpath='{.items[0].metadata.name}')"

t() { "${TALOSCTL}" -n "${NODE}" "$@"; }
say() { printf '\n\033[1m$ %s\033[0m\n' "$*"; }
ts() { date -u +%H:%M:%S; }

# hexaddr 1.1.1.1 -> 01010101, the form of /proc/net/tcp (little endian).
hexaddr() {
  local a b c d
  IFS=. read -r a b c d <<<"$1"
  printf '%02X%02X%02X%02X' "$d" "$c" "$b" "$a"
}

# established <ip>: TCP connections of the host network namespace to <ip>:443 in state ESTABLISHED.
established() {
  t read /proc/net/tcp | awk -v r="$(hexaddr "$1"):01BB" '$3 == r && $4 == "01"' | wc -l
}

# use_doh <ip> <tls name>: replace the ResolverConfig document of the node.
use_doh() {
  t get machineconfig v1alpha1 -o jsonpath='{.spec}' > "${work}/current.yaml"
  python3 - "${work}/current.yaml" "$1" "$2" > "${work}/new.yaml" <<'EOF'
import sys
path, ip, name = sys.argv[1:]
docs, cur = [], []
for line in open(path).read().splitlines():
    if line.strip() == "---":
        docs.append(cur); cur = []
    else:
        cur.append(line)
docs.append(cur)
docs = [d for d in docs if any(l.strip() for l in d) and "kind: ResolverConfig" not in d]
docs.append(["apiVersion: v1alpha1", "kind: ResolverConfig", "nameservers:",
             f"  - address: {ip}", "    protocol: DoH", f"    tlsServerName: {name}",
             # Validation requires host DNS to be enabled by this document when a name server uses DoH.
             "hostDNS:", "  enabled: true", "  forwardKubeDNSToHost: true"])
print("\n---\n".join("\n".join(d) for d in docs))
EOF
  say "talosctl apply-config --mode no-reboot   # ResolverConfig: ${1} DoH ${2}"
  t apply-config --mode no-reboot --file "${work}/new.yaml"
}

# wait_gone <old ip> <new ip>: poll once a second, print the counts, set GONE to the seconds until the old upstream had no connection.
wait_gone() {
  local old="$1" new="$2" start now a b zero=0
  GONE=""
  start="$(date +%s)"
  printf '%-9s %-6s %-22s %-22s\n' time t+s "established ${old}:443" "established ${new}:443"
  while :; do
    now="$(date +%s)"
    a="$(established "${old}")"
    b="$(established "${new}")"
    printf '%-9s %-6s %-22s %-22s\n' "$(ts)" "$((now - start))" "${a}" "${b}"
    if [[ "${a}" == 0 ]]; then
      [[ -z "${GONE}" ]] && GONE="$((now - start))"
      zero=$((zero + 1))
      if (( zero >= 5 && b >= 1 )); then
        break
      fi
    else
      GONE=""
      zero=0
    fi
    if (( now - start > WATCH )); then
      break
    fi
    sleep 1
  done
}

say "talosctl version (node ${NODE})"
t version | sed -n '/Server:/,$p'

say "reachability of the DoH upstreams from the runner"
for u in "https://cloudflare-dns.com/dns-query?name=example.com&type=A" "https://dns.google/resolve?name=example.com&type=A"; do
  if curl -fsS -m 10 -H 'accept: application/dns-json' "${u}" >/dev/null; then echo "ok   ${u}"; else echo "FAIL ${u}"; fi
done

say "talosctl get hostdnsconfig"
t get hostdnsconfig

use_doh 1.1.1.1 cloudflare-dns.com
sleep 3
say "talosctl get dnsupstreams"
t get dnsupstreams

say "kubectl apply  # host-network pod with 16 query loops through 127.0.0.53"
"${KUBECTL}" apply -f - <<EOF
apiVersion: v1
kind: Namespace
metadata:
  name: doh-check
  labels:
    pod-security.kubernetes.io/enforce: privileged
---
apiVersion: v1
kind: Pod
metadata:
  name: doh-load
  namespace: doh-check
spec:
  hostNetwork: true
  nodeName: ${NODENAME}
  tolerations:
    - operator: Exists
  restartPolicy: Never
  containers:
    - name: load
      image: busybox:1.36
      command:
        - sh
        - -c
        - |
          # 16 loops in parallel, so that a query to the upstream is almost always in flight.
          for w in \$(seq 1 16); do
            ( i=0; while true; do i=\$((i + 1)); nslookup "w\$w-q\$i-\$(date +%s%N).example.com" 127.0.0.53 >/dev/null 2>&1; done ) &
          done
          i=0
          while true; do
            i=\$((i + 1))
            if nslookup example.org 127.0.0.53 >/dev/null 2>&1; then echo "\$(date -u +%T) probe \$i ok"; else echo "\$(date -u +%T) probe \$i FAILED"; fi
            sleep 2
          done
EOF
"${KUBECTL}" -n doh-check wait --for=condition=Ready pod/doh-load --timeout=5m

say "waiting for an established connection to 1.1.1.1:443"
ok=""
for _ in $(seq 1 120); do
  if [[ "$(established 1.1.1.1)" -ge 1 ]]; then ok=1; break; fi
  sleep 1
done
if [[ -z "${ok}" ]]; then
  echo "the node opened no connection to 1.1.1.1:443"
  t logs dns-resolve-cache 2>/dev/null | tail -20 || true
  echo "FAIL no connection to the first DoH upstream" > "${OUTDIR}/${LABEL}.verdict"
  exit 1
fi
say "talosctl netstat -t | grep :443"
t netstat -t | grep -E 'Proto|:443' || true

results=()
for cycle in 1 2 3; do
  use_doh 8.8.8.8 dns.google
  say "cycle ${cycle}: connections after the switch 1.1.1.1 -> 8.8.8.8"
  wait_gone 1.1.1.1 8.8.8.8
  results+=("${GONE:-never}")
  say "talosctl netstat -t | grep -E '1.1.1.1|8.8.8.8'"
  t netstat -t | grep -E 'Proto|1\.1\.1\.1:443|8\.8\.8\.8:443' || true

  use_doh 1.1.1.1 cloudflare-dns.com
  say "cycle ${cycle}: connections after the switch 8.8.8.8 -> 1.1.1.1"
  wait_gone 8.8.8.8 1.1.1.1
  results+=("${GONE:-never}")
done

say "kubectl logs doh-load --tail=20   # queries kept succeeding through both switches"
"${KUBECTL}" -n doh-check logs doh-load --tail=10
failed="$("${KUBECTL}" -n doh-check logs doh-load | grep -c FAILED || true)"
"${KUBECTL}" delete namespace doh-check --wait=false >/dev/null

verdict=PASS
for r in "${results[@]}"; do
  if [[ "${r}" == never ]] || (( r > LIMIT )); then verdict=FAIL; fi
done
say "result"
line="${verdict} label=${LABEL} old-upstream-gone-after-each-switch=[${results[*]}]s (limit ${LIMIT}s, watched ${WATCH}s) failed-probe-queries=${failed}"
echo "${line}"
echo "${line}" > "${OUTDIR}/${LABEL}.verdict"
