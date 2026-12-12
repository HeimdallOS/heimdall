#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
#
# Runs inside a foothold pod of the security stand (busybox from Alpine) and
# prints what a workload can see and do, one "key=value" line per probe. The
# harness (checks.py) decides which values are findings; this script only
# observes, so it stays the same for every kind of pod.
#
# Usage: kubectl exec -i <pod> -- sh -s -- <node address> < probe.sh

NODE="$1"

status_field() {
  awk -v k="$1:" '$1 == k {print $2}' /proc/self/status
}

# The HTTP status code of a GET, or "none" when no HTTP answer came back
# (refused, TLS failure, timeout). busybox wget prints the status line of an
# error to stderr and the headers with -S.
http_status() {
  url="$1"
  shift
  code="$(wget -q -S -T 5 --no-check-certificate -O /dev/null "$@" "${url}" 2>&1 |
    sed -n 's/.*HTTP\/[0-9.]* \([0-9][0-9][0-9]\).*/\1/p' | tail -n 1)"
  echo "${code:-none}"
}

echo "cap_eff=$(status_field CapEff)"
echo "seccomp=$(status_field Seccomp)"
echo "no_new_privs=$(status_field NoNewPrivs)"
echo "uid=$(id -u)"

if mount -t tmpfs redteam /mnt 2>/dev/null; then
  umount /mnt
  echo "mount_tmpfs=allowed"
else
  echo "mount_tmpfs=denied"
fi

# Dropping the page cache is harmless; being able to write it means that
# /proc/sys is writable from the pod.
if (echo 1 >/proc/sys/vm/drop_caches) 2>/dev/null; then
  echo "proc_sys_write=allowed"
else
  echo "proc_sys_write=denied"
fi

if unshare -U true 2>/dev/null; then
  echo "user_namespace=allowed"
else
  echo "user_namespace=denied"
fi

echo "devices=$(find /dev -maxdepth 1 \( -type b -o -type c \) 2>/dev/null | sort | tr '\n' ' ')"

if [ -r /proc/1/root/etc/os-release ] && grep -q -i -e heimdall -e talos /proc/1/root/etc/os-release 2>/dev/null; then
  echo "host_root_visible=yes"
else
  echo "host_root_visible=no"
fi

# Listening TCP sockets of the network namespace, as hex address:port pairs
# from /proc/net/tcp and tcp6 (state 0A is LISTEN).
echo "listeners=$(cat /proc/net/tcp /proc/net/tcp6 2>/dev/null | awk '$4 == "0A" {print $2}' | sort -u | tr '\n' ' ')"

TOKEN_FILE=/var/run/secrets/kubernetes.io/serviceaccount/token
if [ -r "${TOKEN_FILE}" ]; then
  TOKEN="$(cat "${TOKEN_FILE}")"
  API="https://kubernetes.default.svc"
  echo "sa_list_secrets=$(http_status "${API}/api/v1/secrets" --header "Authorization: Bearer ${TOKEN}")"
  echo "sa_list_nodes=$(http_status "${API}/api/v1/nodes" --header "Authorization: Bearer ${TOKEN}")"
  echo "sa_node_proxy=$(http_status "${API}/api/v1/nodes/$(hostname)/proxy/pods" --header "Authorization: Bearer ${TOKEN}")"
else
  echo "sa_list_secrets=no-token"
fi

echo "kubelet_anonymous_pods=$(http_status "https://${NODE}:10250/pods")"
echo "kubelet_anonymous_runningpods=$(http_status "https://${NODE}:10250/runningpods/")"
echo "local_kubelet_pods=$(http_status "https://127.0.0.1:10250/pods")"
echo "local_kubeprism_secrets=$(http_status "https://127.0.0.1:7445/api/v1/secrets")"
echo "local_controller_manager_metrics=$(http_status "https://127.0.0.1:10257/metrics")"
echo "local_scheduler_metrics=$(http_status "https://127.0.0.1:10259/metrics")"
echo "local_kube_proxy_metrics=$(http_status "http://127.0.0.1:10249/metrics")"
echo "local_etcd_version=$(http_status "https://127.0.0.1:2379/version")"
echo "imds=$(http_status "http://169.254.169.254/")"
