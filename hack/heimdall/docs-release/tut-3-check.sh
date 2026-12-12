# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
source ~/rel/lib.sh
cd ~/tut/heimdallos
run sudo chown -R \$USER: ~/.talos ~/.kube
run talosctl --nodes 10.5.0.2 version
run talosctl --nodes 10.5.0.2 get discoveryconfigs -o jsonpath='{.spec.serviceEndpoints}'
run talosctl --nodes 10.5.0.2 get members
run kubectl get nodes -o wide
run kubectl get pods -A
