#!/bin/bash
# A patch that the node rejects, then one that it accepts.
source ~/fixes/demo.sh
cd ~/fixes
say "a patch the node rejects"
run cat hosts-bad.yaml
run talosctl -n 10.5.0.5 patch machineconfig --patch @hosts-bad.yaml --dry-run
run talosctl -n 10.5.0.5 patch machineconfig --patch @hosts-bad.yaml
run 'talosctl -n 10.5.0.5 patch machineconfig --patch @hosts-bad.yaml; echo "exit status $?"'
run talosctl -n 10.5.0.5 read /etc/hosts '|' grep -c lab '||' true
say "a patch the node accepts"
run cat hosts.yaml
run talosctl -n 10.5.0.5 patch machineconfig --patch @hosts.yaml --dry-run
run talosctl -n 10.5.0.5 patch machineconfig --patch @hosts.yaml
run talosctl -n 10.5.0.5 read /etc/hosts '|' grep lab
run talosctl -n 10.5.0.5 patch machineconfig --patch @hosts.yaml
