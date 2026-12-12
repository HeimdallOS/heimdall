# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
source ~/rel/lib.sh
cd ~/mig
sleep 60
run talosctl -n 10.5.0.5 get discoveryconfigs -o jsonpath='{.spec.serviceEndpoints}'
run talosctl -n 10.5.0.5 get affiliates --namespace cluster-raw
run talosctl -n 10.5.0.5 get members
run talosctl -n 10.5.0.5 get kubespanpeerstatuses
run 'for ip in 10.5.0.2 10.5.0.3 10.5.0.4; do echo "$ip $(curl -s http://$ip:2122/metrics | grep -E "^discovery_(affiliates|watchers) " | tr "\n" " ")"; done'
run kubectl -n demo exec counter-0 -- cat /data/count /data/log
run ./probe-summary.sh probe.log
