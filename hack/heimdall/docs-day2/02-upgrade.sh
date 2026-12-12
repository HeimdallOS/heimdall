#!/bin/bash
# Upgrades the nodes one by one from v1.15.0-dev.8 to v1.15.0-heimdall.1.
source ~/day2/demo.sh
cd ~
IMG=ghcr.io/heimdallos/installer:v1.15.0-heimdall.1
run talosctl -n 10.5.0.2,10.5.0.3,10.5.0.4,10.5.0.5 version --short
run talosctl -n 10.5.0.2 etcd status
for ip in 10.5.0.2 10.5.0.3 10.5.0.4; do
  run talosctl -n $ip upgrade --image $IMG
  run talosctl -n $ip version --short
  run talosctl -n 10.5.0.2,10.5.0.3,10.5.0.4 etcd status
done
run talosctl -n 10.5.0.5 upgrade --image $IMG
run kubectl get nodes -o wide
run ~/day2/probe-summary.sh
