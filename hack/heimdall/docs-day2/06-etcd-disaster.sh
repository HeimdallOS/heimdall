#!/bin/bash
# Wipes etcd on all three control plane nodes, then restores from the snapshot.
source ~/day2/demo.sh
cd ~
run talosctl -n 10.5.0.2,10.5.0.3,10.5.0.4 reset --graceful=false --reboot --system-labels-to-wipe EPHEMERAL --yes
run talosctl -n 10.5.0.2,10.5.0.3,10.5.0.4 reset --graceful=false --reboot --system-labels-to-wipe EPHEMERAL --yes --force-quorum-loss
run 'sleep 60; until talosctl -n 10.5.0.2 service etcd >/dev/null 2>&1; do sleep 5; done'
run talosctl -n 10.5.0.2 service etcd
run kubectl get nodes --request-timeout=5s
run talosctl -n 10.5.0.2 bootstrap --recover-from=./etcd.snapshot
run 'until talosctl -n 10.5.0.2,10.5.0.3,10.5.0.4 etcd status >/dev/null 2>&1; do sleep 5; done'
run talosctl -n 10.5.0.2,10.5.0.3,10.5.0.4 etcd status
run 'until kubectl get nodes >/dev/null 2>&1; do sleep 5; done'
run kubectl get configmap drill-before drill-after
run kubectl get nodes
run kubectl get pods -o wide
run ~/day2/probe-summary.sh
