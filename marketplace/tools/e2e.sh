#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
#
# Orders HeimdallOS clusters in a kind cluster with KubeVirt, the way somebody
# without Cozystack does, and checks what the guide says about them. It is
# made for a disposable runner of GitHub Actions with KVM: it removes unrelated
# software from the disk and uses ports 5000, 6443 and 50000.
#
#   e2e.sh host <images>    the cluster, KubeVirt, and the images of this commit
#   e2e.sh one              one machine: use it, reboot it, lose its disk
#   e2e.sh worker           a worker that is added later, and an external address
#   e2e.sh three            three machines: one replaced, one evicted, two lost
#   e2e.sh volume           one machine whose disk outlives it
#   e2e.sh logs <directory> what is worth reading after a failure
#
# <images> has heimdallos.iso, installer.txt and heimdall-provisioner-amd64. Every scenario
# ends by uninstalling the release and looking for leftovers. "one" and "three"
# write a terminal recording to $RECORDINGS.
set -euo pipefail

KIND_VERSION=v0.33.0
KUBEVIRT_VERSION=v1.9.0
CDI_VERSION=v1.67.0
CHART_VERSION=0.1.1
marketplace="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
work="${RUNNER_TEMP:-/tmp}/heimdallos-e2e"
recordings="${RECORDINGS:-${work}/recordings}"
export PATH="${work}/bin:${PATH}" KUBECONFIG="${work}/kind.conf"
mkdir -p "${work}/bin" "${recordings}"
cd "${work}"

say() { printf '\n==> %s  %s\n' "$(date -u +%T)" "$*"; }
fail() { echo "FAILED: $*" >&2; exit 1; }
kind_kubectl() { kubectl --context kind-heimdallos "$@"; }
outer() { kind_kubectl --namespace clusters "$@"; }
inner() { kubectl --kubeconfig demo.conf --request-timeout=20s "$@"; }
fetch() { curl -fsSL --retry 5 --retry-all-errors --retry-delay 5 -o "$2" "$1"; }

wait_for() { # seconds, command...
  local deadline=$((SECONDS + $1))
  shift
  until "$@" >/dev/null 2>&1; do
    [ "${SECONDS}" -lt "${deadline}" ] || { "$@" || true; fail "gave up waiting: $*"; }
    sleep 3
  done
}

# shown prints a command as somebody types it and runs it.
shown() {
  # shellcheck disable=SC2016
  printf '\n\033[1;32m$\033[0m \033[1m%s\033[0m\n' "$1"
  sleep "${TYPING:-0}"
  bash -euo pipefail -c "$1"
}

host() {
  local images
  images="${1:?say where the images are, as an absolute path}"
  sudo rm -rf /usr/share/dotnet /usr/local/lib/android /opt/ghc /opt/hostedtoolcache/CodeQL
  sudo chmod 666 /dev/kvm

  fetch "https://github.com/kubernetes-sigs/kind/releases/download/${KIND_VERSION}/kind-linux-amd64" bin/kind
  chmod +x bin/kind
  kind create cluster --name heimdallos --wait 5m
  # Without this, pods on the same node as a machine do not reach the address
  # that the machine took over from its pod.
  docker exec heimdallos-control-plane sysctl -w net.ipv4.conf.all.proxy_arp=1

  docker build --quiet --tag heimdallos.test/node:build --file "${marketplace}/images/node.Dockerfile" "${images}"
  docker build --quiet --tag heimdallos.test/provisioner:build --build-arg TARGETARCH=amd64 \
    --file "${marketplace}/images/provisioner.Dockerfile" "${images}"
  docker image inspect --format '{{index .RepoTags 0}}: {{.Size}} bytes' heimdallos.test/node:build heimdallos.test/provisioner:build
  kind load docker-image --name heimdallos heimdallos.test/node:build heimdallos.test/provisioner:build
  docker rmi heimdallos.test/node:build >/dev/null

  # The chart takes the way of a release: staged, packed, pushed to a registry.
  docker run --detach --name registry --publish 127.0.0.1:5000:5000 registry:2 >/dev/null
  UNPINNED=yes NODE_IMAGE=heimdallos.test/node:build PROVISIONER_IMAGE=heimdallos.test/provisioner:build \
    INSTALLER_IMAGE="$(cat "${images}/installer.txt")" "${marketplace}/tools/stage.sh" staged
  sleep 2
  PLAIN_HTTP=yes "${marketplace}/tools/push-chart.sh" staged/heimdallos "v${CHART_VERSION}" oci://localhost:5000/charts

  # Before KubeVirt, whose API restarts when CDI appears.
  if [ "${CDI:-no}" = yes ]; then
    kind_kubectl apply -f "https://github.com/kubevirt/containerized-data-importer/releases/download/${CDI_VERSION}/cdi-operator.yaml"
    kind_kubectl apply -f "https://github.com/kubevirt/containerized-data-importer/releases/download/${CDI_VERSION}/cdi-cr.yaml"
    kind_kubectl wait cdi/cdi --for=condition=Available --timeout=10m
  fi
  kind_kubectl apply -f "https://github.com/kubevirt/kubevirt/releases/download/${KUBEVIRT_VERSION}/kubevirt-operator.yaml"
  kind_kubectl apply -f "https://github.com/kubevirt/kubevirt/releases/download/${KUBEVIRT_VERSION}/kubevirt-cr.yaml"
  kind_kubectl --namespace kubevirt wait kubevirt/kubevirt --for=condition=Available --timeout=15m
  kind_kubectl create namespace clusters
  # The provisioner has to run where the restricted standard is enforced, and
  # KubeVirt's own pods do not meet it, so its pod is checked on its own.
  kind_kubectl create namespace restricted
  kind_kubectl label namespace restricted pod-security.kubernetes.io/enforce=restricted
  df -h /
}

chart="oci://localhost:5000/charts/heimdallos --version ${CHART_VERSION}"

order() { # values...
  local start="${SECONDS}"
  shown "helm install demo ${chart} --namespace clusters $*"
  provisioner_is_restricted
  wait_for 900 kubeconfig_there
  say "the Kubernetes API answers $((SECONDS - start)) s after the order"
}

kubeconfig_there() { [ -n "$(outer get secret demo-admin-kubeconfig -o jsonpath='{.data.admin\.svc}')" ]; }

# An upgrade that would harm the cluster fails and changes no machine.
refused_upgrade() { # message, values...
  local message="$1" before
  shift
  before="$(machines_there)"
  shown "! helm upgrade demo ${chart} --namespace clusters --reuse-values $* 2>refused.txt; cat refused.txt"
  grep "${message}" refused.txt >/dev/null || fail "the upgrade was not refused for the expected reason"
  [ "${before}" = "$(machines_there)" ] || fail "the refused upgrade changed a machine"
}
machines_there() { outer get vm -o jsonpath='{range .items[*]}{.metadata.uid} {.metadata.generation}{"\n"}{end}'; }

provisioner_is_restricted() {
  outer get deployment demo-provisioner -o json |
    python3 -c 'import json, sys; d = json.load(sys.stdin); d["metadata"] = {"name": "demo-provisioner", "namespace": "restricted"}; d.pop("status", None); json.dump(d, sys.stdout)' |
    kind_kubectl --namespace restricted create --dry-run=server -f - 2>&1 | tee restricted.txt
  ! grep -qi "would violate" restricted.txt || fail "the pod of the provisioner needs more than the restricted standard allows"
}

# The connection ends whenever a machine restarts, so it is opened again.
forward() {
  (while :; do outer port-forward deployment/demo-provisioner 6443 50000 || true; sleep 1; done) >forward.log 2>&1 &
  sleep 3
}

credentials() {
  shown "kubectl -n clusters get secret demo-admin-kubeconfig -o jsonpath='{.data.admin\.svc}' | base64 -d >demo.conf"
  shown "kubectl --kubeconfig demo.conf config set-cluster demo --server https://127.0.0.1:6443"
}

nodes_ready() { [ "$(inner get nodes --no-headers | awk '$2 == "Ready"' | wc -l)" = "$1" ]; }
# The last column says whether a member is still a learner, without a vote.
members() { [ "$(inner get etcdmembers --no-headers | awk '$NF == "false"' | wc -l)" = "$1" ]; }
instance() { outer get vmi "$1" -o jsonpath='{.metadata.uid}'; }
is_new() { [ -n "$(instance "$1")" ] && [ "$(instance "$1")" != "$2" ]; }
boot_id() { inner get node "$1" -o jsonpath='{.status.nodeInfo.bootID}'; }
rebooted() { [ -n "$(boot_id "$1")" ] && [ "$(boot_id "$1")" != "$2" ]; }
node_api() { inner get nodeinfos "$@"; }

replace() { # machine
  local before
  before="$(instance "$1")"
  shown "kubectl -n clusters delete vmi $1"
  wait_for 300 is_new "$1" "${before}"
}

run_pod() {
  shown "kubectl --kubeconfig demo.conf create deployment web --image=registry.k8s.io/e2e-test-images/agnhost:2.53 --replicas=${1:-1} -- /agnhost netexec --http-port=8080"
  shown "kubectl --kubeconfig demo.conf rollout status deployment web --timeout=5m"
  shown "kubectl --kubeconfig demo.conf get pods -o wide"
  inner expose deployment web --port=80 --target-port=8080
  # A pod asks the Service by its name: DNS, the Service network and the pod network work.
  inner run client --image=registry.k8s.io/e2e-test-images/agnhost:2.53 --restart=Never --command -- \
    sh -c 'for i in $(seq 30); do wget -qO- http://web.default.svc.cluster.local/hostname && exit 0; sleep 2; done; exit 1'
  wait_for 120 pod_succeeded client
  inner logs client | grep '^web-'
}
pod_succeeded() { [ "$(inner get pod "$1" -o jsonpath='{.status.phase}')" = Succeeded ]; }

client() {
  local version
  version="v$(sed -n 's/^appVersion: *//p' "${marketplace}/repos/heimdallos/packages/apps/heimdallos/Chart.yaml")"
  [ -x bin/talosctl ] || fetch "https://github.com/HeimdallOS/heimdall/releases/download/${version}/talosctl-linux-amd64" bin/talosctl
  chmod +x bin/talosctl
  shown "kubectl -n clusters get secret demo-node-api -o jsonpath='{.data.talosconfig}' | base64 -d >demo.talosconfig"
  shown "talosctl --talosconfig demo.talosconfig --endpoints 127.0.0.1 version"
  shown "talosctl --talosconfig demo.talosconfig --endpoints 127.0.0.1 get members"
}

uninstall() {
  shown "helm uninstall demo --namespace clusters"
  wait_for 300 nothing_left
  shown "kubectl -n clusters get vm,vmi,pods,services,pdb,secrets,roles,rolebindings,pvc"
}
nothing_left() {
  local left
  left="$(outer get vm,vmi,all,pdb,secrets,serviceaccounts,roles,rolebindings,pvc,configmaps -o name | grep -v -e '^serviceaccount/default$' -e '^configmap/kube-root-ca.crt$' || true)"
  [ -z "${left}" ] || { echo "left: ${left}"; return 1; }
}

one_tour() {
  shown "helm install demo ${chart} --namespace clusters"
  provisioner_is_restricted >/dev/null
  shown "kubectl -n clusters wait secret/demo-admin-kubeconfig --for=jsonpath='{.data.admin\.svc}' --timeout=15m"
  shown "kubectl -n clusters get vmi,pods"
  credentials
  printf '\n# In another terminal: kubectl -n clusters port-forward deployment/demo-provisioner 6443 50000\n'
  forward
  shown "kubectl --kubeconfig demo.conf wait node/demo-0 --for=create --timeout=5m"
  shown "kubectl --kubeconfig demo.conf wait node/demo-0 --for=condition=Ready --timeout=10m"
  shown "kubectl --kubeconfig demo.conf get nodeinfos"
  shown "kubectl --kubeconfig demo.conf get nodeservices"
  shown "kubectl --kubeconfig demo.conf get nodes -o wide"
  run_pod
}

# Other pods reach the API through its Service, and not through the provisioner.
relay_is_private() {
  local address
  address="$(outer get pods -l app.kubernetes.io/name=heimdall-provisioner -o jsonpath='{.items[0].status.podIP}')"
  outer run visitor --image=registry.k8s.io/e2e-test-images/agnhost:2.53 --restart=Never --command -- sh -c \
    "/agnhost connect demo:6443 --timeout=5s && echo service-open; /agnhost connect ${address}:6443 --timeout=5s || /agnhost connect ${address}:50000 --timeout=5s || echo relay-closed"
  wait_for 120 visitor_done
  outer logs visitor | tee visitor.txt
  outer delete pod visitor
  grep service-open visitor.txt >/dev/null || fail "another pod does not reach the API through its Service"
  grep relay-closed visitor.txt >/dev/null || fail "another pod reaches the ports of the provisioner"
}
visitor_done() { [ "$(outer get pod visitor -o jsonpath='{.status.phase}')" = Succeeded ]; }

# The roles of a Cozystack tenant allow this way, and kubectl port-forward not.
through_virtctl() {
  local forwarder
  fetch "https://github.com/kubevirt/kubevirt/releases/download/${KUBEVIRT_VERSION}/virtctl-${KUBEVIRT_VERSION}-linux-amd64" bin/virtctl
  chmod +x bin/virtctl
  say "virtctl -n clusters port-forward vmi/demo-0 16443:6443"
  virtctl --context kind-heimdallos --namespace clusters port-forward vmi/demo-0 16443:6443 >virtctl.log 2>&1 &
  forwarder=$!
  wait_for 60 kubectl --kubeconfig demo.conf --server https://127.0.0.1:16443 --request-timeout=5s get nodes
  shown "kubectl --kubeconfig demo.conf --server https://127.0.0.1:16443 get nodes"
  kill "${forwarder}"
}

one() {
  local boot kubeconfig
  record one one_tour
  forward
  client
  outer logs deployment/demo-provisioner
  relay_is_private
  through_virtctl
  refused_upgrade "storageClass can't change" --set storageClass=standard

  say "a reboot from inside keeps the disk"
  inner create configmap marker --from-literal=kept=yes
  boot="$(boot_id demo-0)"
  printf 'apiVersion: node.heimdallos.dev/v1alpha1\nkind: Reboot\nmetadata:\n  generateName: reboot-\nspec:\n  nodeName: demo-0\n' >reboot.yaml
  shown "cat reboot.yaml && kubectl --kubeconfig demo.conf create -f reboot.yaml"
  wait_for 600 rebooted demo-0 "${boot}"
  wait_for 300 inner get configmap marker
  wait_for 300 nodes_ready 1

  say "a new instance starts an empty cluster with the old credentials"
  kubeconfig="$(outer get secret demo-admin-kubeconfig -o jsonpath='{.data}')"
  replace demo-0
  wait_for 900 nodes_ready 1
  ! inner get configmap marker 2>/dev/null || fail "the disk of the old instance is still there"
  [ "${kubeconfig}" = "$(outer get secret demo-admin-kubeconfig -o jsonpath='{.data}')" ] || fail "the kubeconfig changed"
  shown "kubectl -n clusters logs deployment/demo-provisioner | tail -n 12"
  outer logs deployment/demo-provisioner | grep "came back with an empty disk"
  uninstall
}

over_quota() { outer get events -o jsonpath='{.items[*].message}' | grep "exceeded quota"; }
machine_scheduled() { [ -n "$(outer get pods -l catalog.heimdallos.dev/machine=demo-0 -o jsonpath='{.items[0].spec.nodeName}')" ]; }

worker() {
  local boot before
  # What the guide says about an order that does not start.
  outer create quota small --hard=requests.memory=1Gi
  shown "helm install demo ${chart} --namespace clusters --set external=true --set diskSize=10Gi"
  wait_for 120 over_quota
  shown "kubectl -n clusters get events --sort-by=.lastTimestamp"
  shown "kubectl -n clusters get vmi,pods"
  outer delete quota small
  wait_for 300 machine_scheduled
  sleep 20
  shown "kubectl -n clusters get pods,services"
  shown "kubectl -n clusters get events --sort-by=.lastTimestamp | tail -n 5"
  ! outer get secret demo-0-config 2>/dev/null || fail "a machine starts before the external address is known"
  # Nothing gives addresses to load balancers in kind.
  outer patch service demo-external --subresource=status --type=merge --patch '{"status":{"loadBalancer":{"ingress":[{"ip":"192.0.2.7"}]}}}'
  wait_for 900 kubeconfig_there
  outer get secret demo-admin-kubeconfig -o jsonpath='{.data.admin\.conf}' | base64 -d | grep 'server: https://192.0.2.7:6443'
  credentials
  forward
  shown "kubectl --kubeconfig demo.conf --tls-server-name 192.0.2.7 version"
  wait_for 600 nodes_ready 1

  shown "helm upgrade demo ${chart} --namespace clusters --reuse-values --set workers=1"
  wait_for 900 nodes_ready 2
  wait_for 300 node_api demo-worker-0
  shown "kubectl --kubeconfig demo.conf get nodeinfos"
  run_pod 4
  inner get pods -l app=web -o wide | grep demo-worker-0 || fail "no pod runs on the worker"

  fill_disk

  say "a new size is for the next instance of a machine, and a replaced worker joins again"
  before="$(instance demo-0) $(instance demo-worker-0)"
  shown "helm upgrade demo ${chart} --namespace clusters --reuse-values --set workers=1 --set cores=3 --set diskSize=12Gi"
  sleep 60
  [ "${before}" = "$(instance demo-0) $(instance demo-worker-0)" ] || fail "a new size restarted a machine"
  boot="$(boot_id demo-worker-0)"
  replace demo-worker-0
  wait_for 900 rebooted demo-worker-0 "${boot}"
  wait_for 300 nodes_ready 2
  wait_for 300 node_api demo-worker-0
  shown "kubectl --kubeconfig demo.conf get nodes -o custom-columns=NAME:.metadata.name,CPU:.status.capacity.cpu,DISK:.status.capacity.ephemeral-storage"
  [ "$(inner get nodes -o jsonpath='{.items[*].status.capacity.cpu}')" = "2 3" ] || fail "the new size is not that of the replaced machine only"

  say "an address that changes later"
  outer patch service demo-external --subresource=status --type=merge --patch '{"status":{"loadBalancer":{"ingress":[{"ip":"192.0.2.8"}]}}}'
  wait_for 120 logged "192.0.2.8 came too late for demo-0"
  shown "kubectl -n clusters logs deployment/demo-provisioner | tail -n 3"

  say "a removed worker leaves its Node behind"
  shown "helm upgrade demo ${chart} --namespace clusters --reuse-values --set workers=0"
  wait_for 300 nodes_ready 1
  shown "kubectl --kubeconfig demo.conf get nodes"
  shown "kubectl --kubeconfig demo.conf delete node demo-worker-0"
  uninstall
}

logged() { outer logs deployment/demo-provisioner | grep -- "$1"; }

# disk_usage <machine>: the bytes of the host's disk that the machine's pod uses.
disk_usage() {
  kind_kubectl get --raw /api/v1/nodes/heimdallos-control-plane/proxy/stats/summary |
    python3 -c 'import json, sys; print(max(p.get("ephemeral-storage", {}).get("usedBytes", 0) for p in json.load(sys.stdin)["pods"] if sys.argv[1] in p["podRef"]["name"]))' "$1"
}

# uses_disk <machine> <bytes> says how much the pod uses, for the log of a failure.
uses_disk() {
  local used
  used="$(disk_usage "$1")"
  echo "the pod of $1 uses ${used} bytes, expected more than $2"
  [ "${used}" -gt "$2" ]
}

# What the pods write is in the machine's disk, a file that counts for the
# machine's own pod. The host must not evict it for that.
fill_disk() {
  local before
  before="$(instance demo-0) $(instance demo-worker-0)"
  inner run writer --image=registry.k8s.io/e2e-test-images/agnhost:2.53 --restart=Never \
    --overrides='{"spec":{"nodeName":"demo-worker-0"}}' --command -- sh -c 'dd if=/dev/urandom of=/tmp/data bs=1M count=3072 && sync && sleep 90'
  wait_for 600 pod_succeeded writer
  # The kubelet measures volumes about once a minute, so the first answer can be old.
  # If it stays low, the disk does not count for the pod of the machine, or was not filled.
  wait_for 300 uses_disk demo-worker-0 3221225472
  say "the pod of demo-worker-0 uses $(disk_usage demo-worker-0) bytes of the host's disk"
  outer get pods -l kubevirt.io=virt-launcher -o custom-columns='NAME:.metadata.name,LIMITS:.spec.containers[*].resources.limits.ephemeral-storage,REASON:.status.reason'
  [ "${before}" = "$(instance demo-0) $(instance demo-worker-0)" ] || fail "a machine was replaced while its disk filled"
  ! outer get events -o custom-columns=REASON:.reason --no-headers | grep -x Evicted || fail "the host evicted a machine"
  inner delete pod writer
}

three_tour() {
  shown "kubectl --kubeconfig demo.conf get nodeinfos"
  shown "kubectl --kubeconfig demo.conf get etcdmembers"
  shown "kubectl --kubeconfig demo.conf create configmap marker --from-literal=kept=yes"
  replace_member demo-0
  shown "kubectl --kubeconfig demo.conf get nodeinfos"
  shown "kubectl --kubeconfig demo.conf get etcdmembers"
  shown "kubectl --kubeconfig demo.conf get configmap marker"
}

# The machine installs itself again and takes its place in etcd.
replace_member() {
  local ids
  ids="$(inner get etcdmembers "$1" -o jsonpath='{.spec}{.status}')"
  replace "$1"
  wait_for 120 inner get configmap marker
  say "the other two answer while $1 is away"
  wait_for 900 new_member "$1" "${ids}"
  wait_for 600 nodes_ready 3
  wait_for 600 node_api "$1"
  say "$1 is back"
}
new_member() {
  local ids
  ids="$(inner get etcdmembers "$1" -o jsonpath='{.spec}{.status}')"
  [ -n "${ids}" ] && [ "${ids}" != "$2" ] && members 3
}

machine_pod() { outer get pods -l "catalog.heimdallos.dev/machine=$1" --field-selector=status.phase=Running -o jsonpath='{.items[0].metadata.name}'; }

# evict asks for an eviction as kubectl drain does.
evict() { # machine
  local pod
  pod="$(machine_pod "$1")"
  printf '{"apiVersion":"policy/v1","kind":"Eviction","metadata":{"name":"%s","namespace":"clusters"}}' "${pod}" >eviction.json
  kind_kubectl create --raw "/api/v1/namespaces/clusters/pods/${pod}/eviction" -f eviction.json
}
allowed() { [ "$(outer get pdb demo-control-plane -o jsonpath='{.status.disruptionsAllowed}')" = "$1" ]; }

# watch_learner notes whether a machine is ready, and then whether it is still
# a learner. In this order a machine that has just got its vote is no mistake.
watch_learner() { # machine
  local pod ready address code learner
  while :; do
    pod="$(machine_pod "$1" 2>/dev/null)" || { sleep 1; continue; }
    ready="$(outer get pod "${pod}" -o jsonpath='{.status.conditions[?(@.type=="Ready")].status}' 2>/dev/null || true)"
    address="$(outer get pod "${pod}" -o jsonpath='{.status.podIP}' 2>/dev/null || true)"
    code="$(docker exec heimdallos-control-plane curl -sk -m 2 -o /dev/null -w '%{http_code}' "https://${address}:6443/readyz" || true)"
    learner="$(inner get etcdmembers "$1" --no-headers 2>/dev/null | awk '{print $NF}' || true)"
    echo "ready=${ready:-?} readyz=${code} learner=${learner:-?}"
    sleep 0.5
  done
}

evictions() {
  local ids watcher
  say "the host may take one machine at a time"
  wait_for 300 allowed 1
  shown "kubectl -n clusters get poddisruptionbudget"
  ids="$(inner get etcdmembers demo-1 -o jsonpath='{.spec}{.status}')"
  evict demo-1
  ! evict demo-2 2>evict.txt || fail "the second eviction was allowed"
  cat evict.txt
  grep "disruption budget" evict.txt >/dev/null || fail "the second eviction failed for another reason"
  watch_learner demo-1 >learner.txt &
  watcher=$!
  wait_for 900 new_member demo-1 "${ids}"
  wait_for 600 nodes_ready 3
  wait_for 300 allowed 1
  kill "${watcher}"
  uniq -c learner.txt
  ! grep "ready=True .*learner=true" learner.txt || fail "a learner counted as ready"
}

# Two of three are gone: nothing brings etcd back, the node API still answers.
lost_quorum() {
  local left
  client
  shown "kubectl -n clusters delete vmi demo-0 demo-1"
  wait_for 900 logged "2 of 3 control plane machines lost their data"
  shown "kubectl -n clusters logs deployment/demo-provisioner | tail -n 12"
  shown "kubectl -n clusters get endpointslices -o custom-columns='SERVICE:.metadata.labels.kubernetes\.io/service-name,READY:.endpoints[*].conditions.ready'"
  ! inner get --raw /readyz || fail "the Kubernetes API answers without a quorum"
  # Without --nodes talosctl also asks the addresses of the two that are gone.
  left="$(outer get vmi demo-2 -o jsonpath='{.status.interfaces[0].ipAddress}')"
  wait_for 120 node_api_answers "${left}"
  shown "talosctl --talosconfig demo.talosconfig --endpoints 127.0.0.1 --nodes ${left} service etcd"
  ! logged "request to bootstrap etcd" || fail "the provisioner started a second etcd"
}
node_api_answers() { timeout 20 bin/talosctl --talosconfig demo.talosconfig --endpoints 127.0.0.1 --nodes "$1" version; }

# Follow both identities through the 30 minute discovery TTL. The API may
# disappear during replacement, so keep sampling after a failed request.
watch_replacement() {
  local observer="$1" until_time=$((SECONDS + 1920)) kind complete last_pair=-1
  while (( SECONDS < until_time )); do
    complete=yes
    for kind in affiliates members; do
      say "get ${kind} on ${observer}"
      if ! timeout 8 bin/talosctl --talosconfig demo.talosconfig --endpoints 127.0.0.1 --nodes "${observer}" get "${kind}"; then
        echo "request failed"
        complete=no
      fi
    done
    if [ "${complete}" = yes ]; then last_pair=${SECONDS}; fi
    sleep 5
  done
  (( last_pair >= until_time - 60 )) || fail "no complete discovery sample in the final minute"
}

three() {
  local watcher="" observer
  order --set controlPlanes=3 --set memory=3Gi --set memoryRequest=1536Mi
  credentials
  forward
  wait_for 900 nodes_ready 3
  wait_for 300 members 3
  if [ "${TRACE_REPLACEMENT:-no}" = yes ]; then
    client
    # Only demo-2 survives both replacements. The default node list goes stale.
    observer="$(outer get vmi demo-2 -o jsonpath='{.status.interfaces[0].ipAddress}')"
    [ -n "${observer}" ] || fail "demo-2 has no observer address"
    watch_replacement "${observer}" >"${recordings}/replacement.log" 2>&1 &
    watcher=$!
  fi
  record three three_tour
  outer logs deployment/demo-provisioner

  say "a new provisioner takes over where the old one stopped"
  outer rollout restart deployment/demo-provisioner
  outer rollout status deployment/demo-provisioner --timeout=5m
  # The forwarded port ended with the old pod.
  wait_for 120 inner get configmap marker
  run_pod 3
  refused_upgrade "controlPlanes can't be lowered" --set controlPlanes=1
  evictions
  ! outer logs deployment/demo-provisioner | grep "request to bootstrap etcd" || fail "the new provisioner bootstrapped etcd again"
  if [ -n "${watcher}" ]; then wait "${watcher}"; fi
  lost_quorum
  uninstall
}

volume_size() { outer get pvc demo-0 -o jsonpath='{.spec.resources.requests.storage}'; }

volume() {
  local before size
  order --set storageClass=standard --set host=demo.example
  credentials
  forward
  shown "kubectl --kubeconfig demo.conf --tls-server-name demo.example version"
  wait_for 600 nodes_ready 1
  inner create configmap marker --from-literal=kept=yes
  refused_upgrade "storageClass can't change" --set storageClass=other
  refused_upgrade "storageClass can't change" --set storageClass=
  # The volume was made with the first size and stays as it is.
  size="$(volume_size)"
  shown "helm upgrade demo ${chart} --namespace clusters --reuse-values --set diskSize=25Gi"
  before="$(outer get vmi demo-0 -o jsonpath='{.status.interfaces[0].ipAddress}')"
  replace demo-0
  wait_for 900 inner get configmap marker
  wait_for 600 nodes_ready 1
  say "the cluster is back; its address was ${before} and is $(outer get vmi demo-0 -o jsonpath='{.status.interfaces[0].ipAddress}')"
  wait_for 300 node_api demo-0
  shown "kubectl -n clusters get pvc"
  [ "$(volume_size)" = "${size}" ] || fail "the size of the volume changed"
  run_pod
  uninstall
}

# record runs a function of this script inside asciinema: the recording has
# every command and its output as they happened. asciinema is pure Python and
# runs from its wheel; agg renders the GIF with a font shipped next to it.
record() {
  if [ ! -x bin/agg ]; then
    fetch https://files.pythonhosted.org/packages/55/72/d79812aa210d411f7659fde4bbb1d5ef0e80950ff70f98bfdc57e12787dc/asciinema-2.4.0-py3-none-any.whl asciinema.whl
    echo "249ccf108509d643ddaf38979dac48c99e9e251f597173d8553a30d7a6423104  asciinema.whl" | sha256sum --check --quiet
    python3 -m zipfile -e asciinema.whl asciinema
    fetch https://github.com/asciinema/agg/releases/download/v1.9.0/agg-x86_64-unknown-linux-musl bin/agg
    chmod +x bin/agg
    fetch https://github.com/dejavu-fonts/dejavu-fonts/releases/download/version_2_37/dejavu-fonts-ttf-2.37.tar.bz2 fonts.tar.bz2
    mkdir -p fonts
    tar -xjf fonts.tar.bz2 -C fonts --strip-components=2 --wildcards '*/DejaVuSansMono.ttf' '*/DejaVuSansMono-Bold.ttf'
  fi
  rm -f "$1.passed"
  # asciinema does not pass the exit status on.
  TYPING=1 TERM=xterm-256color PYTHONPATH="${work}/asciinema" python3 -m asciinema rec --overwrite --quiet --cols 150 --rows 36 \
    --title "HeimdallOS in KubeVirt: $1" -c "bash '${marketplace}/tools/e2e.sh' $2 && touch $1.passed" "${recordings}/$1.cast"
  python3 -c 'import json, sys; [print(json.loads(l)[2], end="") for l in list(open(sys.argv[1]))[1:]]' "${recordings}/$1.cast"
  [ -e "$1.passed" ] || fail "the recorded part $1"
  agg --font-dir fonts --font-family "DejaVu Sans Mono" --font-size 14 --idle-time-limit 2 --last-frame-duration 8 \
    "${recordings}/$1.cast" "${recordings}/$1.gif" >agg.log 2>&1
}

logs() {
  local out="${1:?say where to, as an absolute path}"
  mkdir -p "${out}"
  outer get all,vm,vmi,pvc,secrets -o wide >"${out}/outer.txt" 2>&1 || true
  outer get events --sort-by=.lastTimestamp >"${out}/outer-events.txt" 2>&1 || true
  outer describe vmi >"${out}/machines.txt" 2>&1 || true
  outer logs deployment/demo-provisioner >"${out}/provisioner.txt" 2>&1 || true
  outer logs --selector kubevirt.io=virt-launcher --container guest-console-log --tail=-1 --prefix >"${out}/console.txt" 2>&1 || true
  inner get nodes,pods -A -o wide >"${out}/inner.txt" 2>&1 || true
  inner get events -A --sort-by=.lastTimestamp >"${out}/inner-events.txt" 2>&1 || true
  cp forward.log "${out}/" 2>/dev/null || true
  tail -n 40 "${out}/provisioner.txt" "${out}/inner.txt"
  df -h /
  free -h
}

finish() {
  local job
  for job in $(jobs -p); do
    pkill --parent "${job}" || true
    kill "${job}" 2>/dev/null || true
  done
}
trap finish EXIT

case "${1:-}" in
  host | one | one_tour | worker | three | three_tour | volume | logs) "$@" ;;
  *) sed -n '5,21s/^# \{0,1\}//p' "$0" >&2; exit 2 ;;
esac
