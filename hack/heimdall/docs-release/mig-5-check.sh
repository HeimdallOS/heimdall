# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
source ~/rel/lib.sh
cd ~/mig
run talosctl -n 10.5.0.2 health --control-plane-nodes 10.5.0.2,10.5.0.3,10.5.0.4 --worker-nodes 10.5.0.5
run talosctl -n 10.5.0.5 get members
run talosctl -n 10.5.0.5 get kubespanpeerstatuses
run talosctl -n 10.5.0.5 get discoveryconfigs -o jsonpath='{.spec.serviceEndpoints}'
run kubectl -n demo exec counter-0 -- cat /data/count /data/log
run ./probe-summary.sh probe.log
