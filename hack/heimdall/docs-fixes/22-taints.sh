#!/bin/bash
# Labels apply on the worker, the taint waits for a new registration; a control plane node takes taints live.
source ~/fixes/demo.sh
cd ~/fixes
run kubectl get node cfg-worker-1 --show-labels '|' tr "','" "'\n'" '|' grep -E "'zone|storage'"
run kubectl describe node cfg-worker-1 '|' grep -A1 Taints
run talosctl -n 10.5.0.5 logs controller-runtime '|' grep -m1 "'taints from the machine configuration were not applied'"
run talosctl -n 10.5.0.5 read /etc/kubernetes/kubelet.yaml '|' grep -A3 registerWithTaints
run kubectl drain cfg-worker-1 --ignore-daemonsets --delete-emptydir-data
run kubectl delete node cfg-worker-1
run talosctl -n 10.5.0.5 service kubelet restart
run 'sleep 40; kubectl get node cfg-worker-1'
run kubectl describe node cfg-worker-1 '|' grep -A1 Taints
run kubectl get node cfg-worker-1 --show-labels '|' tr "','" "'\n'" '|' grep -E "'zone|storage'"
run cat cp-taint.yaml
run talosctl -n 10.5.0.2 patch machineconfig --patch @cp-taint.yaml
run 'sleep 15; kubectl describe node cfg-controlplane-1 | grep -A2 Taints'
run "talosctl -n 10.5.0.2 get machineconfig v1alpha1 -o jsonpath='{.spec}' > cp1.yaml"
run "sed -i '/^    dedicated: storage:NoSchedule\$/d' cp1.yaml"
run talosctl -n 10.5.0.2 apply-config --file cp1.yaml
run 'sleep 15; kubectl describe node cfg-controlplane-1 | grep -A2 Taints'
run rm -f cp1.yaml
