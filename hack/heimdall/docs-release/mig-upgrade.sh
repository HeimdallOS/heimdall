# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
# Usage: mig-upgrade.sh <node-ip> <image>
source ~/rel/lib.sh
cd ~/mig
node=$1
image=$2
run talosctl -n $node upgrade --image $image
run talosctl -n $node version --short
run talosctl -n 10.5.0.2 etcd members
run kubectl get nodes -o wide
run kubectl -n demo get pods -o wide
run ./probe-summary.sh probe.log
