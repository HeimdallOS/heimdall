#!/bin/bash
# Healthy-cluster checks, then three induced failures and their diagnosis.
source ~/day2/demo.sh
cd ~
say "healthy cluster"
run talosctl -n 10.5.0.2 health --wait-timeout 2m
run talosctl -n 10.5.0.5 services
run talosctl -n 10.5.0.5 dmesg '|' tail -n 5
run talosctl -n 10.5.0.5 events --tail 5 --duration 1s '||' true

say "failure 1: kubelet does not start"
run talosctl -n 10.5.0.5 patch machineconfig --mode=no-reboot -p "'{\"machine\":{\"kubelet\":{\"extraArgs\":{\"no-such-flag\":\"true\"}}}}'"
run sleep 60
run kubectl get nodes
run talosctl -n 10.5.0.5 service kubelet
run talosctl -n 10.5.0.5 logs kubelet --tail 5
run talosctl -n 10.5.0.5 patch machineconfig --mode=no-reboot -p "'[{\"op\":\"remove\",\"path\":\"/machine/kubelet/extraArgs/no-such-flag\"}]'"
run kubectl wait --for=condition=Ready node/ops-worker-1 --timeout=5m

say "failure 2: a control plane node stops answering"
run 'sudo kill -STOP $(pgrep -f "qemu-system.*ops-controlplane-3")'
run sleep 30
run timeout 30 talosctl -n 10.5.0.2,10.5.0.3,10.5.0.4 etcd status
run talosctl -n 10.5.0.2 health --wait-timeout 1m
run 'sudo kill -CONT $(pgrep -f "qemu-system.*ops-controlplane-3")'
run talosctl -n 10.5.0.2 health --wait-timeout 5m

say "failure 3: the worker cannot resolve names"
run talosctl -n 10.5.0.5 get resolvers
run talosctl -n 10.5.0.5 patch machineconfig --mode=no-reboot -p "'{\"machine\":{\"network\":{\"nameservers\":[\"10.5.0.250\"]}}}'"
run talosctl -n 10.5.0.5 get resolvers
run kubectl run dns-test --image=quay.io/prometheus/busybox:latest --restart=Never --overrides "'{\"spec\":{\"nodeName\":\"ops-worker-1\"}}'" -- sleep 3600
run sleep 60
run kubectl get pod dns-test
run kubectl describe pod dns-test '|' tail -n 6
run talosctl -n 10.5.0.5 logs dns-resolve-cache --tail 5 '||' true
run talosctl -n 10.5.0.5 patch machineconfig --mode=no-reboot -p "'[{\"op\":\"remove\",\"path\":\"/machine/network/nameservers\"}]'"
run talosctl -n 10.5.0.5 get resolvers
run kubectl wait --for=condition=Ready pod/dns-test --timeout=5m
run kubectl delete pod dns-test

say "support bundle"
run talosctl -n 10.5.0.2,10.5.0.3,10.5.0.4,10.5.0.5 support -O support.zip
run ls -lh support.zip
run unzip -l support.zip '|' head -n 25
run unzip -l support.zip '|' tail -n 3
