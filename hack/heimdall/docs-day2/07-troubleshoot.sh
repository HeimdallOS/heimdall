#!/bin/bash
# Healthy-cluster checks, then three induced failures and their diagnosis.
source ~/day2/demo.sh
cd ~/day2
say "healthy cluster"
run talosctl -n 10.5.0.2 health --wait-timeout 2m
run talosctl -n 10.5.0.5 services
run talosctl -n 10.5.0.5 dmesg '|' tail -n 5
run timeout 5 talosctl -n 10.5.0.5 events --tail 5 '||' true

say "failure 1: kubelet does not start"
run cat kubelet-bad.yaml
run talosctl -n 10.5.0.5 patch machineconfig --mode=no-reboot --patch @kubelet-bad.yaml
run sleep 60
run kubectl get nodes
run talosctl -n 10.5.0.5 service kubelet
run talosctl -n 10.5.0.5 logs kubelet --tail 5
run cat kubelet-fix.yaml
run talosctl -n 10.5.0.5 patch machineconfig --mode=no-reboot --patch @kubelet-fix.yaml
run kubectl wait --for=condition=Ready node/ops-worker-1 --timeout=5m

say "failure 2: a control plane node stops answering"
run 'sudo kill -STOP $(pgrep -f "^/usr/bin/qemu-system-x86_64 .*ops-controlplane-3")'
run sleep 30
run timeout 30 talosctl -n 10.5.0.2,10.5.0.3,10.5.0.4 etcd status
run talosctl -n 10.5.0.2 health --wait-timeout 1m
run 'sudo kill -CONT $(pgrep -f "^/usr/bin/qemu-system-x86_64 .*ops-controlplane-3")'
run talosctl -n 10.5.0.2 health --wait-timeout 5m

say "failure 3: the DNS server of the network stops"
run talosctl -n 10.5.0.5 get resolvers
run 'sudo kill $(sudo cat ~/.talos/clusters/ops/dnsd.pid); sleep 1; pgrep -af "[t]alosctl dnsd-launch" || echo "the DNS server of the network is stopped"'
run kubectl run dns-test --image=quay.io/prometheus/busybox:latest --restart=Never --overrides "'{\"spec\":{\"nodeName\":\"ops-worker-1\"}}'" -- sleep 3600
run sleep 60
run kubectl get pod dns-test
run kubectl describe pod dns-test '|' tail -n 6
run 'talosctl -n 10.5.0.5 logs dns-resolve-cache --tail 20 | grep -iE "error|fail|timeout" | tail -n 3'
run 'sudo setsid $(command -v talosctl) dnsd-launch --addr 10.5.0.1 --resolv-conf /etc/resolv.conf > /tmp/dnsd.log 2>&1 < /dev/null & echo $! | sudo tee ~/.talos/clusters/ops/dnsd.pid > /dev/null; sleep 2; pgrep -af "[t]alosctl dnsd-launch"'
run kubectl wait --for=condition=Ready pod/dns-test --timeout=5m
run kubectl get pod dns-test
run kubectl delete pod dns-test

say "support bundle"
run talosctl -n 10.5.0.2,10.5.0.3,10.5.0.4,10.5.0.5 support --no-encryption -O support.zip
run ls -lh support.zip
run unzip -l support.zip '|' head -n 25
run unzip -l support.zip '|' tail -n 3
