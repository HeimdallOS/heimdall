# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
source ~/rel/lib.sh
cd ~/mig
run talosctl -n 10.5.0.2 health --control-plane-nodes 10.5.0.2,10.5.0.3,10.5.0.4 --worker-nodes 10.5.0.5
run talosctl -n 10.5.0.2,10.5.0.3,10.5.0.4,10.5.0.5 version --short
run talosctl -n 10.5.0.2 etcd snapshot etcd.snapshot
run sudo ln -sf /usr/local/bin/talosctl-v1.15.0-rc.0 /usr/local/bin/talosctl
run talosctl version --client --short
