#!/bin/bash
# Wipes etcd on all three control plane nodes, then restores from the snapshot.
source ~/day2/demo.sh
cd ~
run talosctl -n 10.5.0.2,10.5.0.3,10.5.0.4 reset --graceful=false --reboot --system-labels-to-wipe EPHEMERAL --yes
run talosctl -n 10.5.0.2,10.5.0.3,10.5.0.4 reset --graceful=false --reboot --system-labels-to-wipe EPHEMERAL --yes --force-quorum-loss
run 'sleep 60; until talosctl -n 10.5.0.2 dmesg 2>/dev/null | grep -q "etcd is waiting to join"; do sleep 5; done'
run 'talosctl -n 10.5.0.2 dmesg | grep "etcd is waiting to join" | tail -n 1'
run talosctl -n 10.5.0.2 service etcd
run kubectl get nodes --request-timeout=5s
run talosctl -n 10.5.0.2 bootstrap --recover-from=./etcd.snapshot
run 'until talosctl -n 10.5.0.2,10.5.0.3,10.5.0.4 etcd status >/dev/null 2>&1; do sleep 5; done'
run talosctl -n 10.5.0.2,10.5.0.3,10.5.0.4 etcd status
run 'until kubectl get nodes >/dev/null 2>&1; do sleep 5; done'
run kubectl get configmap drill-before drill-after
run kubectl wait --for=condition=Ready nodes --all --timeout=10m
run kubectl rollout status deployment/web --timeout=10m
run kubectl get nodes
run kubectl get pods -o wide
run ~/day2/probe-summary.sh
