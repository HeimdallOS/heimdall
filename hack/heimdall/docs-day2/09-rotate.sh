#!/bin/bash
# Issues a new client certificate, then rotates the Talos API and Kubernetes CAs.
source ~/day2/demo.sh
mkdir -p ~/rotate && cd ~/rotate
say "a new client configuration"
run talosctl config info
run talosctl -n 10.5.0.2 config new --roles os:admin --crt-ttl 720h admin.talosconfig
run talosctl --talosconfig admin.talosconfig config info
run talosctl --talosconfig admin.talosconfig -n 10.5.0.2 version --short
run talosctl -n 10.5.0.2 config new --roles os:reader reader.talosconfig
run talosctl --talosconfig reader.talosconfig -n 10.5.0.5 reboot --wait=false

say "rotating the cluster CAs"
run cp ~/.talos/config old.talosconfig
run cp ~/.kube/config old.kubeconfig
run talosctl -n 10.5.0.2 rotate-ca --control-plane-nodes 10.5.0.2,10.5.0.3,10.5.0.4 --worker-nodes 10.5.0.5
run talosctl -n 10.5.0.2 rotate-ca --control-plane-nodes 10.5.0.2,10.5.0.3,10.5.0.4 --worker-nodes 10.5.0.5 --dry-run=false --output new.talosconfig
run talosctl --talosconfig new.talosconfig -n 10.5.0.2,10.5.0.5 version --short
run timeout 20 talosctl --talosconfig old.talosconfig -n 10.5.0.2 version --short
run timeout 20 talosctl --talosconfig admin.talosconfig -n 10.5.0.2 version --short
run cp new.talosconfig ~/.talos/config
run kubectl --kubeconfig old.kubeconfig get nodes --request-timeout=10s
run talosctl -n 10.5.0.2 kubeconfig --force
run kubectl get nodes
run talosctl -n 10.5.0.2 health --wait-timeout 5m
run ~/day2/probe-summary.sh
