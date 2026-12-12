#!/bin/bash
# Kills one control plane VM, removes it from etcd and Kubernetes, and joins a new machine.
source ~/day2/demo.sh
cd ~/replace 2>/dev/null || { mkdir -p ~/replace; cd ~/replace; }
S=~/.talos/clusters/ops
run talosctl -n 10.5.0.2 etcd members
say "power cut on ops-controlplane-3"
run 'sudo kill -9 $(cat '$S'/ops-controlplane-3.pid) $(pgrep -f "^/usr/bin/qemu-system-x86_64 .*ops-controlplane-3")'
run sleep 60
run timeout 20 talosctl -n 10.5.0.4 version --short
run talosctl -n 10.5.0.2 etcd members
run timeout 30 talosctl -n 10.5.0.2,10.5.0.3,10.5.0.4 etcd status
run kubectl get nodes
ID=$(talosctl -n 10.5.0.2 etcd members | awk '$3=="ops-controlplane-3"{print $2}')
run talosctl -n 10.5.0.2 etcd remove-member $ID
run talosctl -n 10.5.0.2 etcd members
run kubectl delete node ops-controlplane-3
say "a new machine boots into maintenance mode"
sudo python3 ~/day2/new-machine.py $S ops-controlplane-3 ops-controlplane-4 10.5.0.4 10.5.0.6 \
  $HOME/img/v1.15.0-heimdall.1/vmlinuz-amd64 $HOME/img/v1.15.0-heimdall.1/initramfs-amd64.xz > ~/replace/new-machine.log 2>&1
sudo rm -f controlplane.yaml
sudo bash -c "cd $S && setsid $(command -v talosctl) qemu-launch < ops-controlplane-4.config > ops-controlplane-4.log 2>&1 & echo \$! > ops-controlplane-4.pid"
run 'until talosctl -n 10.5.0.6 get disks --insecure >/dev/null 2>&1; do sleep 5; done'
run talosctl -n 10.5.0.6 get disks --insecure
run "talosctl -n 10.5.0.3 get machineconfig v1alpha1 -o jsonpath='{.spec}' > controlplane.yaml"
run 'grep -nE "^ *image:" controlplane.yaml'
if ! grep -q 'installer:v1.15.0-heimdall.1' controlplane.yaml; then
  say "install the version the cluster runs now"
  run "sed -i 's#ghcr.io/heimdallos/installer:v[^ ]*#ghcr.io/heimdallos/installer:v1.15.0-heimdall.1#' controlplane.yaml"
  run 'grep -nE "^ *image:" controlplane.yaml | head -n 1'
fi
run talosctl apply-config --insecure -n 10.5.0.6 --file controlplane.yaml
run 'sleep 60; timeout 15m bash -c "until talosctl -n 10.5.0.6 version --short >/dev/null 2>&1; do sleep 10; done"'
run talosctl -n 10.5.0.6 version --short
run 'timeout 15m bash -c "until talosctl -n 10.5.0.2 etcd members 2>/dev/null | grep -q \"ops-controlplane-4.*false\"; do sleep 10; done"'
run talosctl -n 10.5.0.2 etcd members
run talosctl -n 10.5.0.2,10.5.0.3,10.5.0.6 etcd status
run kubectl wait --for=condition=Ready node/ops-controlplane-4 --timeout=10m
run kubectl get nodes -o wide
run talosctl config endpoint 10.5.0.2 10.5.0.3 10.5.0.6
run talosctl -n 10.5.0.2 health --control-plane-nodes 10.5.0.2,10.5.0.3,10.5.0.6 --worker-nodes 10.5.0.5 --wait-timeout 10m
run ~/day2/probe-summary.sh
