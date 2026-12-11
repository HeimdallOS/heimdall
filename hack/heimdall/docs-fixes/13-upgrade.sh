#!/bin/bash
# Upgrades the worker to the build of this run, rolls it back, and reboots it.
source ~/fixes/demo.sh
cd ~
IMG=10.5.0.1:5005/heimdallos/installer:${FIX_TAG}
run talosctl -n 10.5.0.5 version --short
run talosctl -n 10.5.0.5 upgrade --image $IMG
say "the next command right after the upgrade"
run talosctl -n 10.5.0.5 version --short
run kubectl get node ops-worker-1
run talosctl -n 10.5.0.5 read /proc/cmdline
say "rolling back"
run talosctl -n 10.5.0.5 rollback
run talosctl -n 10.5.0.5 version --short
run kubectl get node ops-worker-1
run talosctl -n 10.5.0.5 read /proc/cmdline
say "rollback without waiting"
run talosctl -n 10.5.0.5 upgrade --image $IMG
run talosctl -n 10.5.0.5 rollback --drain=false --wait=false
run 'sleep 20; until talosctl -n 10.5.0.5 version --short >/dev/null 2>&1; do sleep 5; done; kubectl wait --for=condition=Ready node/ops-worker-1 --timeout=5m'
say "reboot, then the next command at once"
run talosctl -n 10.5.0.5 reboot
run talosctl -n 10.5.0.5 version --short
