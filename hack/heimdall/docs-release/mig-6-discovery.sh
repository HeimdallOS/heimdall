# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
source ~/rel/lib.sh
cd ~/mig
run git clone -q --depth 1 https://github.com/HeimdallOS/discovery-service.git
run OUT_DIR=discovery-tls KEEP_ENDPOINT=https://discovery.talos.dev/ discovery-service/deploy/talos/gen-patches.sh 10.5.0.2 10.5.0.3 10.5.0.4
run cat discovery-tls/drop-kept-endpoint.yaml
run talosctl -n 10.5.0.2,10.5.0.3,10.5.0.4 patch mc --patch @discovery-tls/controlplane-patch.yaml
run talosctl -n 10.5.0.5 patch mc --patch @discovery-tls/worker-patch.yaml
for ip in 10.5.0.2 10.5.0.3 10.5.0.4; do
  run talosctl -n $ip reboot
done
run kubectl -n kube-system get pods -l app.kubernetes.io/name=discovery-service -o wide
run sleep 30
run 'for ip in 10.5.0.2 10.5.0.3 10.5.0.4; do echo "$ip $(curl -s http://$ip:2122/metrics | grep -E "^discovery_(affiliates|watchers) " | tr "\n" " ")"; done'
run talosctl -n 10.5.0.2,10.5.0.3,10.5.0.4,10.5.0.5 patch mc --patch @discovery-tls/drop-kept-endpoint.yaml
