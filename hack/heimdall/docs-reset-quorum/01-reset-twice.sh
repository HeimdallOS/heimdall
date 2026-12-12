#!/bin/bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
#
# Pauses the virtual machine of one control plane node, as if it had lost
# power, and shows that resetting a second control plane node is refused
# because the paused node's etcd member no longer answers.
source ~/rq/demo.sh
cd ~
run talosctl -n 10.7.0.3 etcd members
run "sudo pkill -STOP -f '[q]emu-system.*rq-controlplane-1'"
run sleep 20
run talosctl -n 10.7.0.3 etcd members
run talosctl -n 10.7.0.3 reset --graceful=false --dry-run
run talosctl -n 10.7.0.3 reset --dry-run
run ~/rq/confirm.exp no talosctl -n 10.7.0.3 reset --graceful=false
run talosctl -n 10.7.0.4 reset --dry-run
