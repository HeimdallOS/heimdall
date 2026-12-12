# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
source ~/rel/lib.sh
cd ~/mig
run talosctl -n 10.5.0.4 upgrade --image factory.talos.dev/metal-installer/376567988ad370138ad8b2698212367b8edcb69b5fd68c80be1f2ec7d603b4ba:v1.14.8
run talosctl -n 10.5.0.4 version --short
run kubectl get nodes -o wide
run talosctl -n 10.5.0.2 etcd members
run talosctl -n 10.5.0.4 get members
run talosctl -n 10.5.0.4 get kubespanpeerstatuses
run kubectl -n kube-system get pods -l app.kubernetes.io/name=discovery-service -o wide
run ./probe-summary.sh probe.log
