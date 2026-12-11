#!/bin/bash
# Gives the worker a kubelet flag, labels and a taint in one patch.
source ~/fixes/demo.sh
cd ~/fixes
run kubectl get node cfg-worker-1 -o jsonpath="'{.status.capacity.pods}{\"\n\"}'"
run cat kubelet.yaml
run talosctl -n 10.5.0.5 patch machineconfig --patch @kubelet.yaml
run sleep 30
run kubectl get node cfg-worker-1 -o jsonpath="'{.status.capacity.pods}{\"\n\"}'"
run talosctl -n 10.5.0.5 get kubeletspec -o yaml '|' grep max-pods
