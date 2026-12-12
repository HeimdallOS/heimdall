# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
source ~/rel/lib.sh
cd ~/mig
run "curl -fsSL https://raw.githubusercontent.com/rancher/local-path-provisioner/v0.0.38/deploy/local-path-storage.yaml | sed 's#/opt/local-path-provisioner#/var/local-path-provisioner#' | kubectl apply -f -"
run kubectl label namespace local-path-storage pod-security.kubernetes.io/enforce=privileged
run kubectl apply -f workload.yaml
run kubectl -n demo rollout status statefulset/counter --timeout=5m
run kubectl -n demo rollout status deployment/web --timeout=5m
run kubectl -n demo get pods,pvc -o wide
run "nohup ./probe.sh > probe.log 2>&1 &"
pause 5
run tail -n 3 probe.log
run kubectl -n demo exec counter-0 -- cat /data/count /data/log
