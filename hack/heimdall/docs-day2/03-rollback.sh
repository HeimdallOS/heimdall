#!/bin/bash
# Rolls the worker back to the previous version, then upgrades it again.
source ~/day2/demo.sh
cd ~
run talosctl -n 10.5.0.5 version --short
run talosctl -n 10.5.0.5 rollback
run 'sleep 30; until talosctl -n 10.5.0.5 version --short >/dev/null 2>&1; do sleep 5; done'
run talosctl -n 10.5.0.5 version --short
run 'kubectl wait --for=condition=Ready node/ops-worker-1 --timeout=5m'
run kubectl get node ops-worker-1 -o wide
run talosctl -n 10.5.0.5 upgrade --image ghcr.io/heimdallos/installer:v1.15.0-dev.8
run talosctl -n 10.5.0.5 version --short
