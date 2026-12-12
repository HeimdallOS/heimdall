#!/bin/bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
# Sends one request per second to the web Service through its NodePort.
# Like a load balancer in front of the cluster, it tries the nodes in turn
# and counts the request as failed only when no node answers within a second.
nodes=(10.5.0.2 10.5.0.3 10.5.0.4 10.5.0.5)
while true; do
  ts=$(date -u +%H:%M:%S)
  result="FAIL"
  for ip in "${nodes[@]}"; do
    if pod=$(curl -s --max-time 1 "http://${ip}:30080/hostname"); then
      result="ok ${pod} via ${ip}"
      break
    fi
  done
  echo "${ts} ${result}"
  sleep 1
done
