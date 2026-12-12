#!/bin/bash
# Upgrades the nodes one by one from $FROM_RELEASE to $RELEASE.
source ~/day2/demo.sh
cd ~
IMG=ghcr.io/heimdallos/installer:$RELEASE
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
