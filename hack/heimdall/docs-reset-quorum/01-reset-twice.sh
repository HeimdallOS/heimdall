#!/bin/bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
#
# Resets one control plane node without --graceful, then shows that its etcd
# member stays registered and that resetting a second control plane node the
# same way is refused.
source ~/rq/demo.sh
cd ~
run talosctl -n 10.7.0.2 etcd members
run ~/rq/confirm.exp rq-controlplane-1 talosctl -n 10.7.0.2 reset --graceful=false
run sleep 60
run talosctl -n 10.7.0.3 etcd members
run talosctl -n 10.7.0.3 reset --graceful=false --dry-run
run ~/rq/confirm.exp no talosctl -n 10.7.0.3 reset --graceful=false
run 'talosctl -n 10.7.0.3 etcd remove-member $(talosctl -n 10.7.0.3 etcd members | awk "/rq-controlplane-1/ {print \$2}")'
run talosctl -n 10.7.0.3 etcd members
run talosctl -n 10.7.0.3 reset --dry-run
