#!/bin/bash
# Upgrades the worker, rolls it back to the previous version, then upgrades it again.
source ~/day2/demo.sh
cd ~
IMG=ghcr.io/heimdallos/installer:v1.15.0-dev.8
wait_node() { run 'until talosctl -n 10.5.0.5 version --short >/dev/null 2>&1; do sleep 5; done; kubectl wait --for=condition=Ready node/ops-worker-1 --timeout=5m'; }
run talosctl -n 10.5.0.5 version --short
run talosctl -n 10.5.0.5 upgrade --image $IMG
wait_node
run talosctl -n 10.5.0.5 version --short
run talosctl -n 10.5.0.5 read /proc/cmdline
~/day2/facts.sh before-rollback
run talosctl -n 10.5.0.5 rollback
run 'sleep 20; until talosctl -n 10.5.0.5 version --short >/dev/null 2>&1; do sleep 5; done'
wait_node
run talosctl -n 10.5.0.5 version --short
run talosctl -n 10.5.0.5 read /proc/cmdline
run kubectl get node ops-worker-1 -o wide
~/day2/facts.sh after-rollback
run talosctl -n 10.5.0.5 upgrade --image $IMG
wait_node
run talosctl -n 10.5.0.5 version --short
