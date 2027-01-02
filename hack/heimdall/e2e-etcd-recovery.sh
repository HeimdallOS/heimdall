#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
#
# A trial, not for main: loses the etcd of a cluster with three control plane nodes and recovers it
# from a snapshot with kubectl (#296 and #321). Two nodes lose their power, the third is reset.
set -uo pipefail

KUBECTL="${KUBECTL:-kubectl}"
OUT="${NODEAPI_TRANSCRIPT:-/tmp/e2e/nodeapi-transcript.txt}"
G=node.heimdallos.dev
API="/apis/${G}/v1alpha1"
W="$(mktemp -d)"
PAUSE="${PAUSE:-5}"
mkdir -p "$(dirname "${OUT}")"
: > "${OUT}"
RESULTS=()

say() { echo "$*" | tee -a "${OUT}"; }

kubectl() { "${KUBECTL}" "$@"; }

ip_of() { kubectl get node "$1" -o jsonpath='{.status.addresses[?(@.type=="InternalIP")].address}'; }

tctl() { local node="$1"; shift; "${TALOSCTL}" -n "${IP[${node}]}" -e "${IP[${node}]}" "$@"; }

ok() {
  say "\$ $*"
  if ! LAST="$("$@" 2>&1)"; then say "${LAST:0:3000}"; say "FAILED, but must work"; return 1; fi
  say "${LAST:0:3000}"
}

no() {
  local want="$1"; shift
  say "\$ $*"
  if LAST="$("$@" 2>&1)"; then say "${LAST:0:1500}"; say "WORKED, but must be refused"; return 1; fi
  say "${LAST:0:1500}"
  [[ "${LAST}" == *"${want}"* ]] || { say "the refusal does not say \"${want}\""; return 1; }
}

has() { [[ "$1" == *"$2"* ]] || { say "\"$2\" is missing in: ${1:0:600}"; return 1; }; }

power() {
  local f addr
  f="$(find "${TALOS_HOME:-${HOME}/.talos}" /root/.talos -name "$1.config" 2>/dev/null | head -1 || true)"
  addr="$(jq -r '.APIBindAddress | "\(.IP):\(.Port)"' "${f}")"
  curl -sS --fail --max-time 20 -X "$2" "http://${addr}$3"
}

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

# direct sends a request to port 50003 of a node: direct <node> <kubectl arguments>
direct() { local node="$1"; shift; "${KUBECTL}" --kubeconfig="${W}/${node}.kubeconfig" "$@"; }
as_reader() { local node="$1"; shift; "${KUBECTL}" --kubeconfig="${W}/${node}.reader" "$@"; }

# kubeconfig turns a talosconfig into a kubeconfig for a node: kubeconfig <talosconfig> <node> <file>
kubeconfig() {
  python3 - "$1" "${IP[$2]}" > "$3" <<'PY'
import json, re, sys
text = open(sys.argv[1]).read()
get = lambda key: re.findall(r'^\s+%s:\s*(\S+)' % key, text, re.M)[-1]
name = 'node'
print(json.dumps({'apiVersion': 'v1', 'kind': 'Config', 'current-context': name,
    'clusters': [{'name': name, 'cluster': {'server': 'https://%s:50003' % sys.argv[2], 'certificate-authority-data': get('ca')}}],
    'users': [{'name': name, 'user': {'client-certificate-data': get('crt'), 'client-key-data': get('key')}}],
    'contexts': [{'name': name, 'context': {'cluster': name, 'user': name}}]}))
PY
}

# membership prints the phase, the ID and the error of etcd on a node, asked directly.
membership() {
  direct "$1" get --raw "${API}/etcdmembershipstatuses" --request-timeout=10s 2>/dev/null |
    jq -r '.items[0].spec // .items[0].status // {} | "\(.phase // "-") id=\(.memberID // "") error=\(.error // "")"' 2>/dev/null || true
}

# until_membership waits for a text in it: until_membership <node> <regular expression> <tries>
until_membership() {
  local now=""
  for _ in $(seq 1 "$3"); do
    now="$(membership "$1")"
    if [[ "${now}" =~ $2 ]]; then say "etcd on $1: ${now}"; return 0; fi
    sleep "${PAUSE}"
  done
  say "etcd on $1 is not \"$2\" but: ${now:-no answer}"
  direct "$1" get --raw "${API}/etcdmembershipstatuses" --request-timeout=10s 2>&1 | head -c 1500 | tee -a "${OUT}"
  return 1
}

# api_back waits until the Kubernetes API has answered ten times in a row.
api_back() {
  local steady=0
  for _ in $(seq 1 180); do
    if kubectl get --raw /readyz --request-timeout=5s > /dev/null 2>&1; then steady=$((steady + 1)); else steady=0; fi
    (( steady == 10 )) && return 0
    sleep "${PAUSE}"
  done
  say "the Kubernetes API has not come back"
  return 1
}

# wipe_ephemeral resets a node, which then has no etcd data, and waits until it is back.
wipe_ephemeral() {
  local f
  f="$(obj "reset-$1" Reset "{\"nodeName\":\"$1\",\"confirmNodeName\":\"$1\",\"graceful\":false,\"reboot\":true,\"allowQuorumLoss\":true,\"systemLabelsToWipe\":[\"EPHEMERAL\"]}")"
  ok direct "$1" create --validate=false -f "${f}" -o json || return 1
  has "${LAST}" '"phase": "Accepted"'
}

for _ in $(seq 1 60); do kubectl get apiservice "v1alpha1.${G}" >/dev/null 2>&1 && break; sleep 5; done
kubectl wait --for=condition=Available "apiservice/v1alpha1.${G}" --timeout=300s
kubectl wait --for=condition=Ready nodes --all --timeout=600s
mapfile -t CP < <(kubectl get nodes -l node-role.kubernetes.io/control-plane -o name | cut -d/ -f2)
say "control plane: ${CP[*]}"
declare -A IP
for n in "${CP[@]}"; do IP["${n}"]="$(ip_of "${n}")"; say "${n} ${IP[${n}]}, power $(power "${n}" GET /status 2>&1)"; done
ONE="${CP[0]}"
TALOS="${TALOSCONFIG:-${HOME}/.talos/config}"
tctl "${ONE}" config new --roles os:reader "${W}/reader.talosconfig"
for n in "${CP[@]}"; do
  kubeconfig "${TALOS}" "${n}" "${W}/${n}.kubeconfig"
  kubeconfig "${W}/reader.talosconfig" "${n}" "${W}/${n}.reader"
done
RECOVERY="$(obj recovery EtcdRecovery "{\"nodeName\":\"${ONE}\",\"confirmNodeName\":\"${ONE}\"}")"
DB="${W}/etcd.db"

healthy() {
  ok kubectl create configmap -n default trial-before --from-literal=a=b
  kubectl get --raw "${API}/etcdsnapshots/${ONE}/proxy" > "${DB}"
  say "snapshot: $(stat -c %s "${DB}") bytes"
  ok kubectl create configmap -n default trial-after --from-literal=a=b
  ok direct "${ONE}" get etcdmembershipstatuses
  until_membership "${ONE}" "^member id=.+" 3
  no "through kube-apiserver" kubectl create -f "${RECOVERY}"
  no "" direct "${ONE}" create --validate=false -f "${RECOVERY}" --dry-run=server
  no "" direct "${ONE}" create --validate=false -f "${RECOVERY}"
  ok kubectl get --raw /readyz
}

disaster() {
  power "${CP[1]}" POST /poweroff
  power "${CP[2]}" POST /poweroff
  say "power: $(power "${CP[1]}" GET /status) $(power "${CP[2]}" GET /status)"
  wipe_ephemeral "${ONE}"
  until_membership "${ONE}" "^joining id= " 120
  if kubectl get --raw /readyz --request-timeout=10s > /dev/null 2>&1; then say "the Kubernetes API still answers"; return 1; fi
  say "the Kubernetes API is gone"
}

before_upload() {
  no "orbidden" as_reader "${ONE}" create --raw "${API}/etcdrecoveries/${ONE}/snapshot" -f "${DB}"
  no "orbidden" as_reader "${ONE}" create --validate=false -f "${RECOVERY}"
  no "confirmNodeName" direct "${ONE}" create --validate=false -f "$(obj other EtcdRecovery "{\"nodeName\":\"${ONE}\",\"confirmNodeName\":\"${CP[1]}\"}")"
  no "" direct "${ONE}" create --raw "${API}/etcdrecoveries/${CP[1]}/snapshot" -f "${DB}"
  ok direct "${ONE}" create --validate=false -f "${RECOVERY}" --dry-run=server -o json
  has "${LAST}" '"phase": "DryRun"'
}

broken_upload() {
  local part=$(( $(stat -c %s "${DB}") / 2 )) rc=0
  jq -r '.clusters[0].cluster."certificate-authority-data"' "${W}/${ONE}.kubeconfig" | base64 -d > "${W}/ca.pem"
  jq -r '.users[0].user."client-certificate-data"' "${W}/${ONE}.kubeconfig" | base64 -d > "${W}/crt.pem"
  jq -r '.users[0].user."client-key-data"' "${W}/${ONE}.kubeconfig" | base64 -d > "${W}/key.pem"
  # half of the snapshot, then silence until the client is stopped
  { head -c "${part}" "${DB}"; sleep 15; } | timeout 6 curl -sS --cacert "${W}/ca.pem" --cert "${W}/crt.pem" --key "${W}/key.pem" \
    -X POST -T - "https://${IP[${ONE}]}:50003${API}/etcdrecoveries/${ONE}/snapshot" || rc=$?
  say "upload stopped after ${part} bytes, exit code ${rc}"
  # etcd is started in the background, so a refusal now and an error later are both fine
  say "recovery without a snapshot: $(direct "${ONE}" create --validate=false -f "${RECOVERY}" 2>&1)"
  until_membership "${ONE}" "error=.+" 24
}

recover() {
  ok direct "${ONE}" create --raw "${API}/etcdrecoveries/${ONE}/snapshot" -f "${DB}"
  has "${LAST}" "stored the etcd snapshot of $(stat -c %s "${DB}") bytes"
  ok direct "${ONE}" create --validate=false -f "${RECOVERY}" -o json
  has "${LAST}" '"phase": "Accepted"'
  until_membership "${ONE}" "^member id=.+" 60
  api_back
  ok kubectl get nodes
  ok kubectl get configmap -n default trial-before
  no "not found" kubectl get configmap -n default trial-after
  ok kubectl create configmap -n default trial-new --from-literal=a=b
  for _ in $(seq 1 24); do kubectl get etcdmembers > /dev/null 2>&1 && break; sleep "${PAUSE}"; done
  ok kubectl get etcdmembers
  [[ "$(kubectl get etcdmembers --no-headers | wc -l)" -eq 1 ]]
}

others() {
  local n old want=2
  for n in "${CP[1]}" "${CP[2]}"; do
    power "${n}" POST /poweron
    # its etcd still has the data of the old cluster
    until_membership "${n}" "^(member|joining|learner)" 60
    old="$(membership "${n}" | grep -oE 'id=[0-9a-f]*' || true)"
    wipe_ephemeral "${n}"
    # a new ID, because the old member answers until the node goes down
    for _ in $(seq 1 120); do
      [[ "$(membership "${n}")" =~ ^member\ id=[0-9a-f]+ && "$(membership "${n}")" != *"${old}"* ]] && break
      sleep "${PAUSE}"
    done
    say "etcd on ${n} was ${old}, now $(membership "${n}")"
    for _ in $(seq 1 24); do
      [[ "$(kubectl get etcdmembers --no-headers 2>/dev/null | wc -l)" -eq "${want}" ]] && break
      sleep "${PAUSE}"
    done
    ok kubectl get etcdmembers
    [[ "$(kubectl get etcdmembers --no-headers | wc -l)" -eq "${want}" ]]
    want=$((want + 1))
  done
  api_back
  kubectl wait --for=condition=Ready nodes --all --timeout=300s
  ok kubectl get configmap -n default trial-new
  no "not found" kubectl get configmap -n default trial-after
}

check "a healthy cluster refuses the recovery" healthy
check "all of etcd is lost" disaster
check "refusals before the upload" before_upload
check "an upload that breaks off" broken_upload
check "recovery from the snapshot" recover
check "the other control plane nodes join again" others

say ""; say "================ RESULT"
printf '%s\n' "${RESULTS[@]}" | tee -a "${OUT}"
rm -rf "${W}"
[[ "${RESULTS[*]}" != *"FAIL  "* ]]
