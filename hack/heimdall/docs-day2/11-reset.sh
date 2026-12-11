#!/bin/bash
# Shows the reset confirmation, the dry run and the quorum protection, then
# resets the worker and wipes its extra disk.
source ~/day2/demo.sh
cd ~
run talosctl -n 10.5.0.5 reset --dry-run
run talosctl -n 10.5.0.2,10.5.0.3 reset --dry-run
run talosctl -n 10.5.0.2,10.5.0.3 reset --graceful=false
run ~/day2/confirm.exp reboot talosctl -n 10.5.0.5 reset --reboot
run talosctl -n 10.5.0.5 version --short
run ~/day2/confirm.exp ops-worker-1 talosctl -n 10.5.0.5 reset --reboot
run 'sleep 60; until kubectl get node ops-worker-1 -o jsonpath="{.status.conditions[?(@.type==\"Ready\")].status}" 2>/dev/null | grep -q True; do sleep 10; done'
run kubectl get nodes
run talosctl -n 10.5.0.5 get disks
run talosctl -n 10.5.0.5 wipe disk vdb --dry-run
run ~/day2/confirm.exp vdb talosctl -n 10.5.0.5 wipe disk vdb
