#!/bin/bash
# Takes an etcd snapshot with a marker written before and after it.
source ~/day2/demo.sh
cd ~
run kubectl create configmap drill-before --from-literal=written=before-the-snapshot
run talosctl -n 10.5.0.2 etcd snapshot etcd.snapshot
run ls -lh etcd.snapshot
run kubectl create configmap drill-after --from-literal=written=after-the-snapshot
