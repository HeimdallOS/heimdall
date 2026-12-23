#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
set -euo pipefail
if [[ $# != 4 ]]; then
  echo 'usage: rpi5-hardware-check.sh <node-ip> <talosconfig> <expected-kernel-release> <new-evidence-directory>' >&2
  exit 2
fi
node=$1
config=$2
expected=$3
evidence=$4
[[ -f $config && ! -e $evidence ]] || { echo 'talosconfig must exist and evidence directory must be new' >&2; exit 2; }
command -v talosctl >/dev/null
mkdir -m 700 -p "$evidence"
client=(talosctl --talosconfig "$config" --nodes "$node" --endpoints "$node")
"${client[@]}" version > "$evidence/version.txt"
"${client[@]}" read /proc/device-tree/model | tr -d '\000' > "$evidence/model.txt"
if ! grep -Eq '^Raspberry Pi (5($| Model B)|Compute Module 5)' "$evidence/model.txt"; then
  echo 'the node does not identify itself as Raspberry Pi 5 or CM5' >&2
  exit 1
fi
"${client[@]}" read /proc/sys/kernel/osrelease > "$evidence/kernel-release.txt"
if [[ $(cat "$evidence/kernel-release.txt") != "$expected" ]]; then
  echo 'the running kernel does not match the candidate kernel.release artifact' >&2
  exit 1
fi
"${client[@]}" get links -o yaml > "$evidence/links.yaml"
"${client[@]}" get disks -o yaml > "$evidence/disks.yaml"
"${client[@]}" dmesg > "$evidence/dmesg.txt"
"${client[@]}" health --wait-timeout 15m > "$evidence/health.txt"
printf 'PASS: Pi 5/CM5 model, expected kernel, authenticated API and cluster health.\n'
printf 'Still required: review Ethernet/storage logs, cold boots, upgrade/rollback, and module load/rejection tests.\n'
