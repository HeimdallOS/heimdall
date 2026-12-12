# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
source ~/rel/lib.sh
cd ~/mig
run talosctl -n 10.5.0.4 get members
run talosctl -n 10.5.0.4 get kubespanpeerstatuses
run kubectl -n demo exec counter-0 -- cat /data/count /data/log
run ./probe-summary.sh probe.log
