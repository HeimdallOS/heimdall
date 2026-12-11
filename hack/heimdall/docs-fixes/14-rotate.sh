#!/bin/bash
# Rotates the Talos API and Kubernetes CAs: dry run, then the real rotation.
source ~/fixes/demo.sh
mkdir -p ~/rotate && cd ~/rotate
run talosctl -n 10.5.0.2 rotate-ca --control-plane-nodes 10.5.0.2,10.5.0.3,10.5.0.4 --worker-nodes 10.5.0.5
run talosctl -n 10.5.0.2 rotate-ca --control-plane-nodes 10.5.0.2,10.5.0.3,10.5.0.4 --worker-nodes 10.5.0.5 --dry-run=false --output new.talosconfig
run talosctl --talosconfig new.talosconfig -n 10.5.0.2,10.5.0.5 version --short
