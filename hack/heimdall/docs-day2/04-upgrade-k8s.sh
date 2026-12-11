#!/bin/bash
source ~/day2/demo.sh
cd ~
run kubectl get nodes
run talosctl -n 10.5.0.2 upgrade-k8s --to 1.37.4 --dry-run
run talosctl -n 10.5.0.2 upgrade-k8s --to 1.37.4
run kubectl get nodes
run kubectl -n kube-system get pods -l tier=control-plane -o custom-columns=NAME:.metadata.name,IMAGE:.spec.containers[0].image
run ~/day2/probe-summary.sh
