#!/bin/bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
# Summarises the probe log: requests sent, answered and failed.
log=${1:-probe.log}
total=$(wc -l < "$log")
failed=$(grep -c ' FAIL$' "$log")
echo "requests: ${total}, answered: $((total - failed)), failed: ${failed}"
grep ' FAIL$' "$log" | sed 's/^/  /'
