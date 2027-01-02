#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
#
# A trial, not for main: tries every command of the pull requests #309, #316, #288, #290, #310,
# #322, #311, #296, #321 and #317 with kubectl, on three control plane nodes and a worker. nodeapi
# has only its own role in machined here. Each check runs on its own, so one failure does not hide
# the others.
set -uo pipefail

KUBECTL="${KUBECTL:-kubectl}"
OUT="${NODEAPI_TRANSCRIPT:-/tmp/e2e/nodeapi-transcript.txt}"
G=node.heimdallos.dev
API="/apis/${G}/v1alpha1"
W="$(mktemp -d)"
mkdir -p "$(dirname "${OUT}")"
: > "${OUT}"
RESULTS=()

say() { echo "$*" | tee -a "${OUT}"; }
kubectl() { "${KUBECTL}" "$@"; }
ip_of() { kubectl get node "$1" -o jsonpath='{.status.addresses[?(@.type=="InternalIP")].address}'; }
tctl() { local node="$1"; shift; "${TALOSCTL}" -n "$(ip_of "${node}")" "$@"; }

# ok runs a command which must work, and keeps its output in LAST.
ok() {
  say "\$ $*"
  if ! LAST="$("$@" 2>&1)"; then say "${LAST:0:3000}"; say "FAILED, but must work"; return 1; fi
  say "${LAST:0:3000}"
}

# no runs a command which must be refused with a text.
no() {
  local want="$1"; shift
  say "\$ $*"
  if LAST="$("$@" 2>&1)"; then say "${LAST:0:1500}"; say "WORKED, but must be refused"; return 1; fi
  say "${LAST:0:1500}"
  [[ "${LAST}" == *"${want}"* ]] || { say "the refusal does not say \"${want}\""; return 1; }
}

has() { [[ "$1" == *"$2"* ]] || { say "\"$2\" is missing in: ${1:0:600}"; return 1; }; }

# power asks the launcher of a virtual machine: power <node> <GET|POST> <path>
power() {
  local f addr
  f="$(find "${TALOS_HOME:-${HOME}/.talos}" /root/.talos -name "$1.config" 2>/dev/null | head -1)"
  addr="$(jq -r '.APIBindAddress | "\(.IP):\(.Port)"' "${f}")"
  curl -sS --fail --max-time 20 -X "$2" "http://${addr}$3"
}

# missing waits until the cluster has noticed that a node is gone, and answers every request again.
missing() {
  local ready="" steady=0
  for _ in $(seq 1 90); do
    ready="$(kubectl get node "$1" --request-timeout=5s -o jsonpath='{.status.conditions[?(@.type=="Ready")].status}' 2>/dev/null)" || ready="no answer"
    if [[ "${ready}" == Unknown || "${ready}" == False ]]; then steady=$((steady + 1)); else steady=0; fi
    if (( steady == 10 )); then say "$1 is missing, Ready is ${ready}"; return 0; fi
    sleep "${PAUSE:-2}"
  done
  say "the cluster has not noticed that $1 is gone, Ready is ${ready}"
  return 1
}

# clean fails when a network check reported an error, or nothing at all.
clean() { if [[ -z "$1" || "$1" == *'"error"'* ]]; then say "the check failed on the node"; return 1; fi; }

# obj writes an object: obj <file> <kind> <JSON of the spec>
obj() {
  jq -n --arg k "$2" --argjson s "$3" --arg g "${G}/v1alpha1" \
    '{apiVersion:$g, kind:$k, metadata:{generateName:"trial-"}, spec:$s}' > "${W}/$1.json"
  echo "${W}/$1.json"
}

check() {
  say ""; say "################ $1"
  set +e
  ( set -e; "$2" )
  local rc=$?
  if (( rc == 0 )); then RESULTS+=("PASS  $1"); else RESULTS+=("FAIL  $1"); fi
  say "---- $1: $( (( rc == 0 )) && echo PASS || echo FAIL )"
}

for _ in $(seq 1 60); do kubectl get apiservice "v1alpha1.${G}" >/dev/null 2>&1 && break; sleep 5; done
kubectl wait --for=condition=Available "apiservice/v1alpha1.${G}" --timeout=300s
kubectl wait --for=condition=Ready nodes --all --timeout=600s
mapfile -t CP < <(kubectl get nodes -l node-role.kubernetes.io/control-plane -o name | cut -d/ -f2)
WORKER="$(kubectl get nodes -l '!node-role.kubernetes.io/control-plane' -o jsonpath='{.items[0].metadata.name}')"
say "control plane: ${CP[*]}, worker: ${WORKER}"
say "power of ${CP[2]}: $(power "${CP[2]}" GET /status 2>&1)"

for role in reader operator; do
  kubectl create serviceaccount -n default "trial-${role}"
  kubectl create clusterrolebinding "trial-${role}" --clusterrole="${G}:${role}" --serviceaccount="default:trial-${role}"
done
READER="--as=system:serviceaccount:default:trial-reader"
OPERATOR="--as=system:serviceaccount:default:trial-operator"

images() {
  ok kubectl get "images.${G}" -l "${G}/name=${WORKER}" "${READER}"
  has "${LAST}" pause
  local name want got
  name="$(kubectl get "images.${G}" -l "${G}/name=${WORKER}" -o name | head -1)"
  ok kubectl get "${name}" -o yaml
  has "${LAST}" "digest: sha256:"
  want="$(tctl "${WORKER}" image ls --namespace cri | tail -n +2 | awk '{print $(NF>3?2:1)}' | sort -u | wc -l)"
  got="$(kubectl get "images.${G}" -l "${G}/name=${WORKER}" -o json | jq '[.items[] | select(.status.namespace=="cri")] | length')"
  say "images in cri: kubectl ${got}, talosctl ${want} (for reading, the two count names differently)"
}

imagepull() {
  local ref=registry.k8s.io/pause:3.8 f
  for ns in cri system; do
    f="$(obj "pull-${ns}" ImagePull "{\"nodeName\":\"${WORKER}\",\"image\":\"${ref}\",\"namespace\":\"${ns}\"}")"
    ok kubectl create -f "${f}" "${OPERATOR}" -o jsonpath='{.status.phase} {.status.message}'
    has "${LAST}" Accepted
    sleep 5
    ok tctl "${WORKER}" image ls --namespace "${ns}"
    has "${LAST}" "${ref}"
  done
  no "is forbidden" kubectl create -f "${f}" "${READER}"
  f="$(obj pull-missing ImagePull "{\"nodeName\":\"${WORKER}\",\"image\":\"registry.k8s.io/pause:does-not-exist\"}")"
  no "could not pull" kubectl create -f "${f}"
}

alarms() {
  local f; f="$(obj alarm EtcdAlarmDisarm "{\"nodeName\":\"${CP[1]}\"}")"
  ok kubectl create -f "${f}" "${OPERATOR}" -o json
  has "${LAST}" '"phase": "Accepted"'
  no "is forbidden" kubectl create -f "${f}" "${READER}"
}

leader() {
  "${TALOSCTL}" -n "$(ip_of "${CP[0]}")" etcd status 2>/dev/null | tail -1 | grep -oE '\b[0-9a-f]{12,16}\b' | sed -n 2p
}

forfeit() {
  local id node f after
  id="$(leader)"
  say "leader: ${id}"
  node="$(kubectl get etcdmembers -o json | jq -r --arg id "${id}" '.items[] | select(.status.id==$id) | .status.hostname')"
  [[ -n "${node}" ]] || { say "no node for the leader"; return 1; }
  f="$(obj forfeit EtcdForfeitLeadership "{\"nodeName\":\"${node}\"}")"
  no "is forbidden" kubectl create -f "${f}" "${OPERATOR}"
  ok kubectl create -f "${f}" --dry-run=server -o jsonpath='{.status.phase}'
  has "${LAST}" DryRun
  ok kubectl create -f "${f}" -o json
  has "${LAST}" '"phase": "Accepted"'
  sleep 3
  after="$(leader)"
  say "leader afterwards: ${after}"
  [[ -n "${after}" && "${after}" != "${id}" ]] || { say "the leader did not change"; return 1; }
}

diagnostics() {
  local target; target="$(ip_of "${CP[0]}")"
  ok kubectl get --raw "${API}/diagnostics/${WORKER}/proxy/ping?target=${target}&count=2" "${OPERATOR}"
  clean "${LAST}"
  ok kubectl get --raw "${API}/diagnostics/${WORKER}/proxy/traceroute?target=${target}&maxHops=3"
  clean "${LAST}"
  ok kubectl get --raw "${API}/diagnostics/${WORKER}/proxy/resolve?name=registry.k8s.io"
  clean "${LAST}"
  ok kubectl get --raw "${API}/diagnostics/${WORKER}/proxy/ping?target=172.20.1.250&count=2"
  has "${LAST}" '"summary"'
  no "count" kubectl get --raw "${API}/diagnostics/${WORKER}/proxy/ping?target=${target}&count=abc"
  no "orbidden" kubectl get --raw "${API}/diagnostics/${WORKER}/proxy/ping?target=${target}" "${READER}"
}

# kube-apiserver reads a parameter named timeout itself and ends the whole request after it.
diagnostics_timeout() {
  ok kubectl get --raw "${API}/diagnostics/${WORKER}/proxy/ping?target=172.20.1.250&count=3&timeout=1s"
  has "${LAST}" '"summary"'
}

# longest prints the number of packets in a capture and the length of the longest one as captured.
longest() {
  python3 - "$1" <<'PY'
import struct, sys
d = open(sys.argv[1], 'rb').read(); i, n = 24, []
while i + 16 <= len(d):
    size = struct.unpack('<I', d[i+8:i+12])[0]; n.append(size); i += 16 + size
print(len(n), max(n, default=0))
PY
}

# kube-apiserver ends a request after 60 seconds, unless its subresource is a long-running one.
long_streams() {
  local link rc=0 start count size
  start="$(date +%s)"
  timeout 75 "${KUBECTL}" get --raw "${API}/kernellogs/${WORKER}/log?follow=true" > "${W}/long-log" 2> "${W}/long-log.err" || rc=$?
  say "kernel log followed for $(( $(date +%s) - start )) s, exit code ${rc} (124 is our own limit of 75 s): $(cat "${W}/long-log.err")"
  local log_rc="${rc}"
  link="$("${TALOSCTL}" -n "$(ip_of "${WORKER}")" get addresses -o json | jq -r --arg ip "$(ip_of "${WORKER}")/" 'select(.spec.address | startswith($ip)) | .spec.linkName' | head -1)"
  rc=0; start="$(date +%s)"
  timeout 75 "${KUBECTL}" get --raw "${API}/packetcaptures/${WORKER}/proxy?interface=${link}&snapLen=64&maxDuration=2m" > "${W}/long.pcap" 2> "${W}/long.err" || rc=$?
  say "packets captured for $(( $(date +%s) - start )) s, exit code ${rc}: $(cat "${W}/long.err")"
  read -r count size < <(longest "${W}/long.pcap")
  say "it has ${count} packets, the longest with ${size} bytes"
  (( count > 0 && size <= 68 )) # snapLen, and 4 bytes for a VLAN
  rc_ping=0; start="$(date +%s)"
  kubectl get --raw "${API}/diagnostics/${WORKER}/proxy/ping?target=$(ip_of "${CP[0]}")&count=70" > "${W}/long-ping" 2> "${W}/long-ping.err" || rc_ping=$?
  say "70 pings took $(( $(date +%s) - start )) s, exit code ${rc_ping}: $(tail -1 "${W}/long-ping") $(cat "${W}/long-ping.err")"
  [[ "${log_rc}" == 124 && "${rc}" == 124 && "${rc_ping}" == 0 ]]
}

kernellog() {
  ok kubectl get --raw "${API}/kernellogs/${WORKER}/log" "${OPERATOR}"
  has "${LAST}" "Linux version"
  timeout 40 "${KUBECTL}" get --raw "${API}/kernellogs/${WORKER}/log?follow=true&tail=true" > "${W}/follow" 2>&1 &
  local pid=$!
  sleep 5
  ok tctl "${WORKER}" service kubelet restart
  local rc=0
  wait "${pid}" || rc=$?
  say "followed for 40 s, exit code ${rc}, $(wc -l < "${W}/follow") new lines"
  tail -5 "${W}/follow" | tee -a "${OUT}"
  [[ "${rc}" == 124 ]]
  grep -q kubelet "${W}/follow"
  no "orbidden" kubectl get --raw "${API}/kernellogs/${WORKER}/log" "${READER}"
  kubectl wait --for=condition=Ready "node/${WORKER}" --timeout=300s
}

capture() {
  local link f="${W}/capture.pcap"
  link="$("${TALOSCTL}" -n "$(ip_of "${WORKER}")" get addresses -o json | jq -r --arg ip "$(ip_of "${WORKER}")/" 'select(.spec.address | startswith($ip)) | .spec.linkName' | head -1)"
  say "interface of ${WORKER}: ${link}"
  timeout 15 "${KUBECTL}" get --raw "${API}/packetcaptures/${WORKER}/proxy?interface=${link}" "${OPERATOR}" > "${f}" || true
  ok tcpdump -nn -c 5 -r "${f}"
  say "packets: $(tcpdump -nn -r "${f}" 2>/dev/null | wc -l)"
  (( $(tcpdump -nn -r "${f}" 2>/dev/null | wc -l) > 5 ))
  no "" kubectl get --raw "${API}/packetcaptures/${WORKER}/proxy?interface=nope0"
  no "interface" kubectl get --raw "${API}/packetcaptures/${WORKER}/proxy"
  no "at most" kubectl get --raw "${API}/packetcaptures/${WORKER}/proxy?interface=${link}&maxDuration=10m1s"
  no "at most" kubectl get --raw "${API}/packetcaptures/${WORKER}/proxy?interface=${link}&maxSize=104857601"
  no "orbidden" kubectl get --raw "${API}/packetcaptures/${WORKER}/proxy?interface=${link}" "${READER}"
}

# A capture ends by itself at its limits, and a fourth one at the same time is refused.
capture_limits() {
  local link start took size pids=() p
  link="$("${TALOSCTL}" -n "$(ip_of "${WORKER}")" get addresses -o json | jq -r --arg ip "$(ip_of "${WORKER}")/" 'select(.spec.address | startswith($ip)) | .spec.linkName' | head -1)"
  start="$(date +%s)"
  timeout 60 "${KUBECTL}" get --raw "${API}/packetcaptures/${WORKER}/proxy?interface=${link}&maxDuration=8s" > "${W}/short.pcap"
  took=$(( $(date +%s) - start ))
  say "a capture with maxDuration=8s took ${took} s"
  (( took >= 7 && took <= 20 ))
  say "packets in it: $(tcpdump -nn -r "${W}/short.pcap" 2>/dev/null | wc -l)"
  (( $(tcpdump -nn -r "${W}/short.pcap" 2>/dev/null | wc -l) > 0 ))
  timeout 60 "${KUBECTL}" get --raw "${API}/packetcaptures/${WORKER}/proxy?interface=${link}&maxSize=5000" > "${W}/small.pcap"
  size="$(stat -c %s "${W}/small.pcap")"
  say "a capture with maxSize=5000 has ${size} bytes"
  (( size == 5000 ))
  for p in 1 2 3; do
    timeout 60 "${KUBECTL}" get --raw "${API}/packetcaptures/${WORKER}/proxy?interface=${link}&maxDuration=25s" > "${W}/c${p}" 2>&1 & pids+=($!)
  done
  sleep 6
  no "too many concurrent" kubectl get --raw "${API}/packetcaptures/${WORKER}/proxy?interface=${link}"
  for p in "${pids[@]}"; do wait "${p}"; done
  # for the description only: on a control plane node the answer of kube-apiserver is in the capture
  link="$("${TALOSCTL}" -n "$(ip_of "${CP[0]}")" get addresses -o json | jq -r --arg ip "$(ip_of "${CP[0]}")/" 'select(.spec.address | startswith($ip)) | .spec.linkName' | head -1)"
  for p in 65536 128; do
    start="$(date +%s)"
    timeout 60 "${KUBECTL}" get --raw "${API}/packetcaptures/${CP[0]}/proxy?interface=${link}&maxDuration=30s&snapLen=${p}" > "${W}/cp.pcap" || true
    say "on ${CP[0]} with snapLen=${p}: $(( $(date +%s) - start )) s, $(stat -c %s "${W}/cp.pcap") bytes, packets and longest: $(longest "${W}/cp.pcap")"
  done
  link="$("${TALOSCTL}" -n "$(ip_of "${WORKER}")" get addresses -o json | jq -r --arg ip "$(ip_of "${WORKER}")/" 'select(.spec.address | startswith($ip)) | .spec.linkName' | head -1)"
  # the places are free again
  kubectl get --raw "${API}/packetcaptures/${WORKER}/proxy?interface=${link}&maxSize=5000" > "${W}/again.pcap"
}

bundle() {
  local n f
  for n in "${WORKER}" "${CP[1]}"; do
    f="${W}/bundle-${n}.zip"
    kubectl get --raw "${API}/supportbundles/${n}/archive" "${OPERATOR}" > "${f}"
    python3 - "${f}" <<'PY' | tee -a "${OUT}"
import re, sys, zipfile
z = zipfile.ZipFile(sys.argv[1]); assert z.testzip() is None
names = z.namelist(); print(len(names), 'files,', sum(i.file_size for i in z.infolist()), 'bytes')
for n in names:
    if n.endswith('errors.txt'): print('errors.txt:', z.read(n).decode(errors='replace')[:2500])
bad = [n for n in names if re.search(rb'BEGIN [A-Z0-9 ]*PRIVATE KEY', z.read(n))]
print('files with a private key:', bad); sys.exit(1 if bad or len(names) < 10 else 0)
PY
  done
  no "orbidden" kubectl get --raw "${API}/supportbundles/${WORKER}/archive" "${READER}"
}

defragment() {
  local f; f="$(obj defrag EtcdDefragment "{\"nodeName\":\"${CP[2]}\"}")"
  ok tctl "${CP[2]}" etcd status
  ok kubectl create -f "${f}" --dry-run=server "${OPERATOR}" -o jsonpath='{.status.phase}'
  has "${LAST}" DryRun
  ok kubectl create -f "${f}" "${OPERATOR}" -o jsonpath='{.status.phase} {.status.message}'
  has "${LAST}" Accepted
  ok tctl "${CP[2]}" etcd status
  no "is forbidden" kubectl create -f "${f}" "${READER}"
  f="$(obj defrag-worker EtcdDefragment "{\"nodeName\":\"${WORKER}\"}")"
  no "" kubectl create -f "${f}"
}

downgrade() {
  local version minor f
  version="$(kubectl get pods,nodes -A >/dev/null 2>&1; "${TALOSCTL}" -n "$(ip_of "${CP[0]}")" etcd status | tail -1 | grep -oE '\b3\.[0-9]+\.[0-9]+\b' | head -1)"
  minor=$(( $(cut -d. -f2 <<<"${version}") - 1 ))
  say "etcd ${version}, downgrade to 3.${minor}"
  f="$(obj dg-validate EtcdDowngrade "{\"nodeName\":\"${CP[0]}\",\"action\":\"validate\",\"version\":\"3.${minor}\"}")"
  ok kubectl create -f "${f}" -o json
  f="$(obj dg-far EtcdDowngrade "{\"nodeName\":\"${CP[0]}\",\"action\":\"validate\",\"version\":\"3.1\"}")"
  no "refused" kubectl create -f "${f}"
  f="$(obj dg-enable EtcdDowngrade "{\"nodeName\":\"${CP[0]}\",\"action\":\"enable\",\"version\":\"3.${minor}\"}")"
  no "is forbidden" kubectl create -f "${f}" "${OPERATOR}"
  ok kubectl create -f "${f}" -o json
  f="$(obj dg-cancel EtcdDowngrade "{\"nodeName\":\"${CP[0]}\",\"action\":\"cancel\"}")"
  ok kubectl create -f "${f}" -o json
  has "${LAST}" '"phase": "Accepted"'
}

snapshot() {
  local f="${W}/etcd.db" size sum want n
  for n in "${CP[@]}"; do
    kubectl get --raw "${API}/etcdsnapshots/${n}/proxy" > "${f}"
    size="$(stat -c %s "${f}")"
    sum="$(head -c -32 "${f}" | sha256sum | cut -d' ' -f1)"
    want="$(tail -c 32 "${f}" | od -An -v -tx1 | tr -d ' \n')"
    say "snapshot of ${n}: ${size} bytes, checksum $([[ "${sum}" == "${want}" ]] && echo valid || echo WRONG)"
    [[ "${sum}" == "${want}" ]]
  done
  no "orbidden" kubectl get --raw "${API}/etcdsnapshots/${CP[1]}/proxy" "${READER}"
  no "orbidden" kubectl get --raw "${API}/etcdsnapshots/${CP[1]}/proxy" "${OPERATOR}"
  no "" kubectl get --raw "${API}/etcdsnapshots/${WORKER}/proxy"
  # a client that leaves in the middle must not hurt the service
  timeout 1 "${KUBECTL}" get --raw "${API}/etcdsnapshots/${CP[1]}/proxy" 2>/dev/null | head -c 1000 > /dev/null || true
  ok tctl "${CP[1]}" service nodeapi
  has "${LAST}" Running
}

disk_content() { "${TALOSCTL}" -n "$(ip_of "${WORKER}")" get discoveredvolumes -o json | jq -r --arg d "$1" 'select(.metadata.id | startswith($d)) | .metadata.id + " " + (.spec.name // "-")'; }

fill_disk() {
  kubectl -n kube-system delete pod trial-mkfs --ignore-not-found --wait
  cat > "${W}/mkfs.yaml" <<YAML
apiVersion: v1
kind: Pod
metadata: {name: trial-mkfs, namespace: kube-system}
spec:
  nodeName: ${WORKER}
  restartPolicy: Never
  containers:
    - name: mkfs
      image: docker.io/library/alpine:3.22
      command: [sh, -c, "apk add -q e2fsprogs && mkfs.ext4 -q -F /dev/$1"]
      securityContext: {privileged: true}
      volumeMounts: [{name: dev, mountPath: /dev}]
  volumes: [{name: dev, hostPath: {path: /dev}}]
YAML
  kubectl apply -f "${W}/mkfs.yaml"
  kubectl -n kube-system wait --for=jsonpath='{.status.phase}'=Succeeded pod/trial-mkfs --timeout=180s
  sleep 5
}

wipe() {
  local disk system f
  ok tctl "${WORKER}" get disks
  system="$("${TALOSCTL}" -n "$(ip_of "${WORKER}")" get systemdisk -o json | jq -r .spec.diskID)"
  disk="$("${TALOSCTL}" -n "$(ip_of "${WORKER}")" get disks -o json | jq -r --arg s "${system}" 'select((.spec.transport // "")!="" and .metadata.id!=$s and (.spec.readonly|not)) | .metadata.id' | head -1)"
  say "system disk ${system}, spare disk ${disk}"
  [[ -n "${disk}" && -n "${system}" ]]
  f="$(obj wipe-unconfirmed Wipe "{\"nodeName\":\"${WORKER}\",\"devices\":[\"${disk}\"]}")"
  no "confirmNodeName" kubectl create -f "${f}"
  f="$(obj wipe-other Wipe "{\"nodeName\":\"${WORKER}\",\"confirmNodeName\":\"${CP[0]}\",\"devices\":[\"${disk}\"]}")"
  no "confirmNodeName" kubectl create -f "${f}"
  f="$(obj wipe-system Wipe "{\"nodeName\":\"${WORKER}\",\"confirmNodeName\":\"${WORKER}\",\"devices\":[\"${system}\"]}")"
  no "refused to wipe" kubectl create -f "${f}"
  # because of the volumes on it, not because nodeapi may not wipe
  has "${LAST}" volume
  for method in fast zeroes; do
    fill_disk "${disk}"
    say "before (${method}): $(disk_content "${disk}")"
    has "$(disk_content "${disk}")" ext
    f="$(obj "wipe-${method}" Wipe "{\"nodeName\":\"${WORKER}\",\"confirmNodeName\":\"${WORKER}\",\"devices\":[\"${disk}\"],\"method\":\"${method}\"}")"
    no "is forbidden" kubectl create -f "${f}" "${OPERATOR}"
    ok kubectl create -f "${f}" --dry-run=server -o jsonpath='{.status.phase} {.status.message}'
    has "$(disk_content "${disk}")" ext
    ok kubectl create -f "${f}" -o jsonpath='{.status.phase} {.status.message}'
    for _ in $(seq 1 24); do [[ "$(disk_content "${disk}")" == *ext* ]] || break; sleep 5; done
    say "after (${method}): $(disk_content "${disk}")"
    [[ "$(disk_content "${disk}")" != *ext* ]]
  done
}

recovery() {
  local f; f="$(obj recovery EtcdRecovery "{\"nodeName\":\"${CP[0]}\",\"confirmNodeName\":\"${CP[0]}\"}")"
  no "came through kube-apiserver" kubectl create -f "${f}"
  no "came through kube-apiserver" kubectl create --raw "${API}/etcdrecoveries/${CP[0]}/snapshot" -f "${W}/etcd.db"
}

removal() {
  local gone="${CP[2]}" id f
  f="$(obj removal-unknown EtcdRemoval "{\"nodeName\":\"${CP[0]}\",\"memberID\":\"00000000deadbeef\"}")"
  no "" kubectl create -f "${f}"
  no "" kubectl create -f "${f}" --dry-run=server
  id="$(kubectl get etcdmembers -o json | jq -r --arg h "${gone}" '.items[] | select(.status.hostname==$h) | .status.id')"
  [[ -n "${id}" ]]
  f="$(obj removal EtcdRemoval "{\"nodeName\":\"${CP[0]}\",\"memberID\":\"${id}\"}")"
  no "is forbidden" kubectl create -f "${f}" "${OPERATOR}"
  # after a shutdown the launcher starts the machine again, after this it stays off
  power "${gone}" POST /poweroff
  say "power of ${gone}: $(power "${gone}" GET /status)"
  # until the load balancer notices, it still sends requests to the node without power
  missing "${gone}"
  ok kubectl create -f "${f}" -o json
  has "${LAST}" '"phase": "Accepted"'
  # the node was just switched off, so a request may still be sent to its kube-apiserver
  for _ in $(seq 1 12); do kubectl get etcdmembers > /dev/null 2>&1 && break; sleep 10; done
  ok kubectl get etcdmembers
  [[ "$(kubectl get etcdmembers --no-headers | wc -l)" -eq 2 && "${LAST}" != *"${id}"* ]]
}

health() {
  local n log bad events
  for n in "${WORKER}" "${CP[0]}" "${CP[1]}"; do
    events="$(tctl "${n}" read /sys/fs/cgroup/system/nodeapi/memory.events)"
    say "nodeapi on ${n}: peak $(tctl "${n}" read /sys/fs/cgroup/system/nodeapi/memory.peak) of $(tctl "${n}" read /sys/fs/cgroup/system/nodeapi/memory.max) bytes"
    grep -qx 'oom_kill 0' <<<"${events}"
    log="$(tctl "${n}" logs auditd)"
    bad="$(grep -E 'avc: +denied .*scontext=system_u:system_r:(nodeapi_t|init_t|unconfined_service_t):' <<<"${log}" | grep nodeapi | sort | uniq -c | head -20 || true)"
    say "SELinux denials for nodeapi on ${n}: ${bad:-none}"
    tctl "${n}" logs nodeapi | grep -iE 'panic|"level":"error"' | tail -5 | tee -a "${OUT}" || true
    [[ -z "${bad}" ]]
    log="$(tctl "${n}" logs nodeapi; tctl "${n}" logs machined)"
    bad="$(grep -iE 'not authorized|PermissionDenied' <<<"${log}" | sort | uniq -c | head -20 || true)"
    say "refusals of machined on ${n}: ${bad:-none}"
  done
}

check "#309 images" images
check "#316 imagepulls" imagepull
check "#288 etcdalarmsdisarm" alarms
check "#288 etcdforfeits" forfeit
check "#290 diagnostics" diagnostics
check "#290 diagnostics with a timeout" diagnostics_timeout
check "#290, #310 longer than 60 seconds" long_streams
check "#310 kernellogs" kernellog
check "#310 packetcaptures" capture
check "#310 limits of packetcaptures" capture_limits
check "#322 supportbundles" bundle
check "#311 etcddefragments" defragment
check "#311 etcddowngrades" downgrade
check "#296 etcdsnapshots" snapshot
check "#321 etcdrecoveries through kube-apiserver" recovery
check "#317 wipes" wipe
check "health of nodeapi" health
check "#311 etcdremovals" removal

say ""; say "================ RESULT"
printf '%s\n' "${RESULTS[@]}" | tee -a "${OUT}"
rm -rf "${W}"
[[ "${RESULTS[*]}" != *"FAIL  "* ]]
