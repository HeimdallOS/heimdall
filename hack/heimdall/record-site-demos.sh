#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
#
# Trial branch only: records the terminal sessions for three how-to pages of the
# website against the QEMU cluster of an e2e run (three control plane nodes and
# one worker): node metrics, the machine CA in Kubernetes and the CA rotation.
#
# Every command is typed and run for real.

set -uo pipefail

: "${TALOSCONFIG:?}" "${KUBECONFIG:?}" "${INTEGRATION_TEST:?}"

OUT=/tmp/e2e/site
WORK=/tmp/e2e/site-work
E2E_TALOSCONFIG="${TALOSCONFIG}"
E2E_KUBECONFIG="${KUBECONFIG}"
E2E_HOME="${HOME}"
REPO="${PWD}"
TALOSCTL="${PWD}/_out/talosctl-linux-amd64"
KUBECTL="$(realpath "$(command -v "${KUBECTL:-kubectl}")")"

rm -rf "${OUT}" "${WORK}"
mkdir -p "${OUT}" "${WORK}/bin" "${WORK}/home/.talos" "${WORK}/home/.kube" "${WORK}/dir"
ln -s "${TALOSCTL}" "${WORK}/bin/talosctl"
ln -s "${KUBECTL}" "${WORK}/bin/kubectl"
cp "${TALOSCONFIG}" "${WORK}/home/.talos/config"
cp "${KUBECONFIG}" "${WORK}/home/.kube/config"
unset TALOSCONFIG KUBECONFIG
export HOME="${WORK}/home" PATH="${WORK}/bin:${PATH}" TERM=xterm-256color
cd "${WORK}/dir" || exit 1

cat > "${WORK}/steps.sh" <<'STEPS'
# Prints every command as if typed, then runs it.
run() {
  printf '\033[1;32m$\033[0m '
  local text="$*" i
  for ((i = 0; i < ${#text}; i++)); do
    printf '%s' "${text:i:1}"
    sleep 0.02
  done
  printf '\n'
  eval "$@" || true
  sleep 1.5
}
STEPS

record() {
  local name="$1"
  { cat "${WORK}/steps.sh"; cat; } > "${WORK}/${name}.sh"
  echo "==> recording ${name}"
  timeout -k 10 1500 asciinema rec --overwrite --quiet --cols 140 --rows 40 --command "bash ${WORK}/${name}.sh" "${OUT}/${name}.cast"
}

# ---------------------------------------------------------------- files

cat > pods-only.yaml <<'YAML'
apiVersion: v1alpha1
kind: NodeMetricsConfig
listenAddresses:
  - "[::]:9100"
allowedSubnets:
  - 10.244.0.0/16
YAML

cat > node-metrics.yaml <<'YAML'
apiVersion: v1alpha1
kind: NodeMetricsConfig
listenAddresses:
  - "[::]:9100"
allowedSubnets:
  - 10.244.0.0/16
  - 172.20.1.0/24
YAML

cat > node-metrics-off.yaml <<'YAML'
apiVersion: v1alpha1
kind: NodeMetricsConfig
$patch: delete
YAML

cat > prometheus.yaml <<'YAML'
apiVersion: v1
kind: ServiceAccount
metadata:
  name: prometheus
  namespace: monitoring
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: prometheus-nodes
rules:
  - apiGroups: [""]
    resources: [nodes]
    verbs: [get, list, watch]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata:
  name: prometheus-nodes
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: ClusterRole
  name: prometheus-nodes
subjects:
  - kind: ServiceAccount
    name: prometheus
    namespace: monitoring
---
apiVersion: v1
kind: ConfigMap
metadata:
  name: prometheus
  namespace: monitoring
data:
  prometheus.yml: |
    global:
      scrape_interval: 15s
    scrape_configs:
      - job_name: nodes
        kubernetes_sd_configs:
          - role: node
        relabel_configs:
          - source_labels: [__meta_kubernetes_node_address_InternalIP]
            target_label: __address__
            replacement: ${1}:9100
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: prometheus
  namespace: monitoring
spec:
  selector:
    matchLabels: {app: prometheus}
  template:
    metadata:
      labels: {app: prometheus}
    spec:
      serviceAccountName: prometheus
      securityContext:
        runAsNonRoot: true
        runAsUser: 65534
        seccompProfile: {type: RuntimeDefault}
      containers:
        - name: prometheus
          image: quay.io/prometheus/prometheus:v3.17.0
          args: [--config.file=/etc/prometheus/prometheus.yml, --storage.tsdb.path=/prometheus]
          securityContext:
            allowPrivilegeEscalation: false
            capabilities: {drop: [ALL]}
          volumeMounts:
            - {name: config, mountPath: /etc/prometheus}
            - {name: data, mountPath: /prometheus}
      volumes:
        - name: config
          configMap: {name: prometheus}
        - name: data
          emptyDir: {}
YAML

cat > machine-ca.yaml <<'YAML'
apiVersion: v1alpha1
kind: KubeMachineCAConfig
configMap:
  namespaces:
    - node-tools
clusterTrustBundle: true
YAML

cat > machine-ca-off.yaml <<'YAML'
apiVersion: v1alpha1
kind: KubeMachineCAConfig
$patch: delete
YAML

cat > check-node.yaml <<'YAML'
apiVersion: v1
kind: Pod
metadata:
  name: check-node
  namespace: node-tools
spec:
  restartPolicy: Never
  securityContext:
    runAsNonRoot: true
    runAsUser: 65534
    seccompProfile: {type: RuntimeDefault}
  containers:
    - name: openssl
      image: docker.io/alpine/openssl:3.5.10
      command: [sh, -c]
      args:
        - |
          openssl s_client -connect 172.20.1.5:50000 -verify_ip 172.20.1.5 \
            -CAfile /etc/machine-ca/ca.crt -verify_return_error -brief </dev/null 2>&1 |
            awk '{print} /^Verification: OK/ {ok = 1} END {exit !ok}'
      securityContext:
        allowPrivilegeEscalation: false
        capabilities: {drop: [ALL]}
      volumeMounts:
        - {name: machine-ca, mountPath: /etc/machine-ca}
  volumes:
    - name: machine-ca
      configMap:
        name: machine-ca.crt
YAML

sed -e 's/name: check-node$/name: check-node-bundle/' -e '/^      configMap:$/,$d' check-node.yaml > check-node-bundle.yaml
cat >> check-node-bundle.yaml <<'YAML'
      projected:
        sources:
          - clusterTrustBundle:
              name: heimdall-machine-ca
              path: ca.crt
YAML

# The same check against the CA of Kubernetes, which must fail.
sed -e 's/name: check-node$/name: check-node-wrong-ca/' -e 's#/etc/machine-ca/ca.crt#/var/run/secrets/kubernetes.io/serviceaccount/ca.crt#' check-node.yaml > check-node-wrong-ca.yaml

# A client that keeps running and connects to a node every two seconds with the mounted CA.
cat > client.yaml <<'YAML'
apiVersion: v1
kind: Pod
metadata:
  name: client
  namespace: node-tools
spec:
  securityContext:
    runAsNonRoot: true
    runAsUser: 65534
    seccompProfile: {type: RuntimeDefault}
  containers:
    - name: openssl
      image: docker.io/alpine/openssl:3.5.10
      command: [sh, -c]
      args:
        - |
          while true; do
            if openssl s_client -connect 172.20.1.5:50000 -verify_ip 172.20.1.5 -CAfile /etc/machine-ca/ca.crt -verify_return_error -brief </dev/null 2>&1 | grep -q "^Verification: OK"; then r=ok; else r=failed; fi
            echo "$(date -u +%H:%M:%S) CAs=$(grep -c BEGIN /etc/machine-ca/ca.crt) $r"
            sleep 2
          done
      securityContext:
        allowPrivilegeEscalation: false
        capabilities: {drop: [ALL]}
      volumeMounts:
        - {name: machine-ca, mountPath: /etc/machine-ca}
  volumes:
    - name: machine-ca
      configMap:
        name: machine-ca.crt
YAML

# A web service that has to answer while the CAs are rotated.
cat > web.yaml <<'YAML'
apiVersion: apps/v1
kind: Deployment
metadata: {name: web, namespace: default}
spec:
  replicas: 2
  selector: {matchLabels: {app: web}}
  template:
    metadata: {labels: {app: web}}
    spec:
      containers:
        - name: web
          image: registry.k8s.io/e2e-test-images/agnhost:2.53
          args: [netexec, --http-port=8080]
---
apiVersion: v1
kind: Service
metadata: {name: web, namespace: default}
spec:
  type: NodePort
  selector: {app: web}
  ports: [{port: 80, targetPort: 8080, nodePort: 30080}]
YAML

cp ./*.yaml "${OUT}/"

kubectl version > "${OUT}/versions.txt" 2>&1
talosctl -n 172.20.1.2 version --short >> "${OUT}/versions.txt" 2>&1
kubectl get nodes -o wide >> "${OUT}/versions.txt" 2>&1
kubectl create namespace monitoring
kubectl create namespace node-tools
kubectl apply -f web.yaml
kubectl rollout status deploy/web --timeout=5m

# ---------------------------------------------------------------- metrics

NODES=172.20.1.2,172.20.1.3,172.20.1.4,172.20.1.5

cat > "${WORK}/targets.sh" <<'SH'
pod=$(kubectl -n monitoring get pods -l app=prometheus -o jsonpath='{.items[0].metadata.name}')
kubectl get --raw "/api/v1/namespaces/monitoring/pods/${pod}:9090/proxy/api/v1/targets" |
  jq -r '.data.activeTargets[] | [.labels.instance, .scrapeUrl, .health, .lastError] | @tsv'
SH

# With the pod network alone: which targets does Prometheus reach, and what does the runner get?
record metrics-pods-only <<EOS
run curl -sS --max-time 5 http://172.20.1.5:9100/metrics
run talosctl -n ${NODES} patch machineconfig --patch @pods-only.yaml
sleep 5
run curl -sS --max-time 5 http://172.20.1.5:9100/metrics
run kubectl apply -f prometheus.yaml
run kubectl -n monitoring rollout status deploy/prometheus --timeout=5m
run kubectl -n monitoring get pods -o wide
sleep 45
run "kubectl -n monitoring exec deploy/prometheus -- promtool query instant http://localhost:9090 up"
bash ${WORK}/targets.sh
run talosctl -n ${NODES} patch machineconfig --patch @node-metrics-off.yaml
run kubectl delete -f prometheus.yaml
sleep 5
EOS

record metrics <<EOS
run cat node-metrics.yaml
run talosctl -n ${NODES} patch machineconfig --patch @node-metrics.yaml
sleep 5
run talosctl -n 172.20.1.5 service metricsd
run "curl -s http://172.20.1.5:9100/metrics | grep -E '^(node_load1|node_memory_MemAvailable_bytes|heimdall_service_healthy)'"
run kubectl apply -f prometheus.yaml
run kubectl -n monitoring rollout status deploy/prometheus --timeout=5m
sleep 45
run "kubectl -n monitoring exec deploy/prometheus -- promtool query instant http://localhost:9090 up"
run "kubectl -n monitoring exec deploy/prometheus -- promtool query instant http://localhost:9090 'node_memory_MemAvailable_bytes / node_memory_MemTotal_bytes'"
run "kubectl -n monitoring exec deploy/prometheus -- promtool query instant http://localhost:9090 'heimdall_service_healthy == 0'"
EOS

curl -s http://172.20.1.5:9100/metrics > "${OUT}/metrics-worker.txt"
curl -s http://172.20.1.2:9100/metrics > "${OUT}/metrics-controlplane.txt"

record metrics-off <<EOS
run cat node-metrics-off.yaml
run talosctl -n ${NODES} patch machineconfig --patch @node-metrics-off.yaml
sleep 5
run talosctl -n 172.20.1.5 service metricsd
run curl -sS --max-time 5 http://172.20.1.5:9100/metrics
EOS

kubectl delete -f prometheus.yaml

# ---------------------------------------------------------------- machine CA

CONTROL_PLANES=172.20.1.2,172.20.1.3,172.20.1.4

record machine-ca <<EOS
run cat machine-ca.yaml
run talosctl -n ${CONTROL_PLANES} patch machineconfig --patch @machine-ca.yaml
sleep 10
run kubectl -n node-tools get configmap machine-ca.crt
run "kubectl -n node-tools get configmap machine-ca.crt -o jsonpath='{.data.ca\\.crt}' | openssl x509 -noout -subject -dates"
run cat check-node.yaml
run kubectl apply -f check-node.yaml
run "kubectl -n node-tools wait pod/check-node --for=jsonpath='{.status.phase}'=Succeeded --timeout=3m"
run kubectl -n node-tools logs check-node
run kubectl get clustertrustbundle heimdall-machine-ca
run tail -n 9 check-node-bundle.yaml
run kubectl apply -f check-node-bundle.yaml
run "kubectl -n node-tools wait pod/check-node-bundle --for=jsonpath='{.status.phase}'=Succeeded --timeout=3m"
run kubectl -n node-tools logs check-node-bundle
EOS

record machine-ca-wrong <<'EOS'
run kubectl apply -f check-node-wrong-ca.yaml
run "kubectl -n node-tools wait pod/check-node-wrong-ca --for=jsonpath='{.status.phase}'=Failed --timeout=3m"
run kubectl -n node-tools logs check-node-wrong-ca
EOS

kubectl -n node-tools get pods -o wide > "${OUT}/pods.txt" 2>&1
kubectl -n node-tools get pod check-node -o jsonpath='{.status.containerStatuses[0].imageID}' >> "${OUT}/pods.txt" 2>&1
kubectl apply -f client.yaml
kubectl -n node-tools wait pod/client --for=condition=Ready --timeout=3m

# ---------------------------------------------------------------- rotation

ROTATE="--control-plane-nodes ${CONTROL_PLANES} --worker-nodes 172.20.1.5"

record talosconfig <<EOS
run talosctl config info
run talosctl -n 172.20.1.2 config new --roles os:admin --crt-ttl 720h admin.talosconfig
run talosctl --talosconfig admin.talosconfig config info
run talosctl --talosconfig admin.talosconfig -n 172.20.1.2 version --short
run talosctl -n 172.20.1.2 config new --roles os:reader reader.talosconfig
run talosctl --talosconfig reader.talosconfig -n 172.20.1.5 reboot --wait=false
EOS

while true; do
  if curl -fsS --max-time 2 -o /dev/null http://172.20.1.5:30080/; then echo "$(date -u +%H:%M:%S) ok"; else echo "$(date -u +%H:%M:%S) failed"; fi
  sleep 1
done > "${OUT}/web-probe.txt" 2>&1 &
PROBE=$!

# The second terminal: what clients see while rotate-ca waits.
(
  until [[ -e talos-ca.crt ]]; do sleep 1; done
  sleep 80
  record rotate-second-terminal <<'EOS'
run "kubectl -n node-tools get configmap machine-ca.crt -o jsonpath='{.data.ca\.crt}' | grep -c BEGIN"
run kubectl -n node-tools logs client --tail 3
run openssl x509 -in talos-ca.crt -noout -subject -dates
run talosctl --talosconfig old.talosconfig -n 172.20.1.2 version --short
run talosctl --talosconfig new.talosconfig -n 172.20.1.2 version --short
EOS
) &
SECOND=$!

record rotate <<EOS
run talosctl -n 172.20.1.2 rotate-ca ${ROTATE}
run cp ~/.talos/config old.talosconfig
run cp ~/.kube/config old.kubeconfig
run talosctl -n 172.20.1.2 rotate-ca ${ROTATE} --dry-run=false --output new.talosconfig --wait-before-switch 3m
run ls new.talosconfig talos-ca.crt
EOS

wait "${SECOND}"

record rotate-check <<'EOS'
run talosctl --talosconfig new.talosconfig -n 172.20.1.2,172.20.1.5 version --short
run timeout 20 talosctl --talosconfig old.talosconfig -n 172.20.1.2 version --short
run timeout 20 talosctl --talosconfig admin.talosconfig -n 172.20.1.2 version --short
run kubectl --kubeconfig old.kubeconfig get nodes --request-timeout=10s
run cp new.talosconfig ~/.talos/config
run talosctl -n 172.20.1.2 kubeconfig --force
run kubectl get nodes
run talosctl -n 172.20.1.2 health --wait-timeout 5m
EOS

cp new.talosconfig "${HOME}/.talos/config"
talosctl -n 172.20.1.2 kubeconfig --force
sleep 90
kill "${PROBE}"
kubectl -n node-tools logs client > "${OUT}/client.txt" 2>&1

# ---------------------------------------------------------------- an interrupted rotation

record rotate-interrupted <<EOS
run timeout --foreground --signal=INT 60 talosctl -n 172.20.1.2 rotate-ca ${ROTATE} --kubernetes=false --dry-run=false --output second.talosconfig --wait-before-switch 10m
run talosctl -n 172.20.1.2 version --short
run timeout 20 talosctl --talosconfig second.talosconfig -n 172.20.1.2 version --short
run talosctl -n 172.20.1.2 rotate-ca ${ROTATE} --kubernetes=false
run talosctl -n 172.20.1.2 rotate-ca ${ROTATE} --kubernetes=false --dry-run=false --output third.talosconfig --remove-other-cas
run talosctl --talosconfig third.talosconfig -n ${NODES} version --short
run talosctl --talosconfig third.talosconfig -n 172.20.1.2 rotate-ca ${ROTATE} --kubernetes=false
run timeout 20 talosctl --talosconfig second.talosconfig -n 172.20.1.2 version --short
EOS

[[ -e third.talosconfig ]] && cp third.talosconfig "${HOME}/.talos/config"

record machine-ca-off <<EOS
run cat machine-ca-off.yaml
run talosctl -n ${CONTROL_PLANES} patch machineconfig --patch @machine-ca-off.yaml
sleep 10
run kubectl -n node-tools get configmap machine-ca.crt
run kubectl get clustertrustbundle heimdall-machine-ca
EOS

cp "${HOME}/.talos/config" "${E2E_TALOSCONFIG}"
grep -l "PRIVATE KEY" "${OUT}"/* && { echo "a recording holds a private key" >&2; rm -rf "${OUT}"; exit 1; }
ls -l "${OUT}"

# ---------------------------------------------------------------- tests which the short run skips

cp "${HOME}/.kube/config" "${E2E_KUBECONFIG}"
export HOME="${E2E_HOME}" TALOSCONFIG="${E2E_TALOSCONFIG}" KUBECONFIG="${E2E_KUBECONFIG}"
cd "${REPO}" || exit 1

timeout 5400 "${INTEGRATION_TEST}" -test.v -test.timeout 85m -talos.failfast=false -talos.verifyukibooted=false \
  -talos.talosctlpath "${TALOSCTL}" -talos.kubectlpath "${KUBECTL}" -talos.helmpath "${HELM:-helm}" -talos.kubestrpath "${KUBESTR:-kubestr}" \
  -talos.provisioner qemu -talos.name e2e-qemu -talos.rotate-ca \
  -test.run 'TestIntegration/api.(MachineCASuite|NodeMetricsSuite|RotateCASuite)$'
