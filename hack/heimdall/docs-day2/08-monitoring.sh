#!/bin/bash
# Installs kube-prometheus-stack and checks that every target is scraped.
source ~/day2/demo.sh
cd ~/day2
run cat metrics-cp.yaml
for ip in 10.5.0.2 10.5.0.3 10.5.0.4; do
  run talosctl -n $ip patch machineconfig --patch @metrics-cp.yaml
  run 'sleep 30; talosctl -n 10.5.0.2 health --wait-timeout 10m 2>&1 | tail -n 1'
done
KV=$(kubectl version -o json | jq -r .serverVersion.gitVersion | sed s/^v//)
run talosctl -n 10.5.0.2 upgrade-k8s --to $KV
run kubectl -n kube-system rollout status daemonset/kube-proxy --timeout=5m
run "talosctl -n 10.5.0.2 get machineconfig v1alpha1 -o jsonpath='{.spec}' | grep -A3 -E '^kind: (KubeControllerManagerConfig|KubeSchedulerConfig|EtcdMemberConfig|KubeProxyConfig)'"
run kubectl create namespace monitoring
run kubectl label namespace monitoring pod-security.kubernetes.io/enforce=privileged
run cat kps-values.yaml
run helm repo add prometheus-community https://prometheus-community.github.io/helm-charts
run helm install kps prometheus-community/kube-prometheus-stack --namespace monitoring --values kps-values.yaml --wait --timeout 15m
run kubectl -n monitoring get pods -o wide
run 'setsid nohup kubectl -n monitoring port-forward svc/kps-kube-prometheus-stack-prometheus 9090:9090 >/dev/null 2>&1 & sleep 5'
run sleep 90
run "curl -s localhost:9090/api/v1/targets | jq -r '.data.activeTargets[] | [.labels.job, .labels.instance, .health] | @tsv' | sort | column -t"
run "curl -s localhost:9090/api/v1/query --data-urlencode 'query=node_memory_MemAvailable_bytes / node_memory_MemTotal_bytes' | jq -r '.data.result[] | [.metric.instance, (.value[1] | tonumber * 100 | floor | tostring) + \"%\"] | @tsv'"
run "curl -s localhost:9090/api/v1/query --data-urlencode 'query=etcd_server_has_leader' | jq -r '.data.result[] | [.metric.instance, .value[1]] | @tsv'"
