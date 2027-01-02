#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
#
# Tries the commands of nodeapi with kubectl, through kube-apiserver and with the permissions of its
# three roles. `make nodeapi-check` runs it with the mock of a cluster, also on a Mac.
#
# LONG=1 adds the streams that last longer than the 60 seconds of a usual request.

set -uo pipefail

G=node.heimdallos.dev
API="/apis/${G}/v1alpha1"
W="$(mktemp -d)"
trap 'rm -rf "${W}"' EXIT
FAILED=0
LAST=""

fail() { FAILED=$((FAILED + 1)); echo "FAIL  $*"; }

# ok <text> <command...>: the command works, and its output has the text.
ok() {
  local want="$1"; shift
  if ! LAST="$("$@" 2>&1)"; then fail "must work: $*"; echo "${LAST:0:800}"; return; fi
  if [[ "${LAST}" != *"${want}"* ]]; then fail "\"${want}\" is missing in the output of: $*"; echo "${LAST:0:800}"; return; fi
  echo "ok    $*" | cut -c1-150
}

# no <text> <command...>: the command is refused, and the refusal has the text.
no() {
  local want="$1"; shift
  if LAST="$("$@" 2>&1)"; then fail "must be refused: $*"; return; fi
  if [[ "${LAST}" != *"${want}"* ]]; then fail "the refusal of this does not say \"${want}\": $*"; echo "${LAST:0:800}"; return; fi
  echo "ok    refused: $*" | cut -c1-150
}

is() { if [[ "$2" == "$3" ]]; then echo "ok    $1: $2"; else fail "$1: $2, but it must be $3"; fi; }

# still_runs <seconds> <file> <command...>: the command is still running after this time. Then it is ended.
still_runs() {
  local seconds="$1" file="$2"; shift 2
  "$@" > "${file}" 2>&1 &
  local pid=$!
  disown "${pid}"
  sleep "${seconds}"
  if kill "${pid}" 2> /dev/null; then echo "ok    runs for ${seconds} s: $*" | cut -c1-150; else fail "ended within ${seconds} s: $*"; tail -3 "${file}"; fi
}

as() { local user="$1"; shift; kubectl --context "${user}" "$@"; }

# create <user> <kind> <JSON of the spec> [flags...]
create() {
  local user="$1" kind="$2" spec="$3"; shift 3
  echo "{\"apiVersion\":\"${G}/v1alpha1\",\"kind\":\"${kind}\",\"metadata\":{\"generateName\":\"trial-\"},\"spec\":${spec}}" |
    as "${user}" create -f - -o json "$@"
}

raw() { local user="$1"; shift; as "${user}" get --raw "${API}/$1"; }

reads() {
  ok worker-1 as reader get nodeinfos
  ok worker-1.kubelet as reader get nodeservices
  ok worker-1.eth0 as reader get linkstatuses
  ok cp-2 as reader get etcdmembers
  ok registry.k8s.io/pause as reader get images -l "${G}/name=worker-1" -o yaml
  ok "log of kubelet 3" raw reader nodeservices/worker-1.kubelet/log
  ok worker-1 kubectl --context direct-reader --server "https://127.0.0.1:50003" get nodeinfos
}

actions() {
  local worker='"nodeName":"worker-1"' cp='"nodeName":"cp-1"'

  ok Accepted create operator Reboot "{${worker}}"
  no "cannot create resource" create reader Reboot "{${worker}}"
  ok Accepted create operator ImagePull "{${worker},\"image\":\"registry.k8s.io/pause:3.8\"}"
  no "could not pull" create operator ImagePull "{${worker},\"image\":\"registry.k8s.io/missing:1\"}"
  no "confirmNodeName" create admin Reset "{${worker},\"confirmNodeName\":\"cp-1\"}"
  no "cannot create resource" create operator Reset "{${worker},\"confirmNodeName\":\"worker-1\"}"
  ok DryRun create admin Reset "{${worker},\"confirmNodeName\":\"worker-1\"}" --dry-run=server
  ok Accepted create admin Reset "{${worker},\"confirmNodeName\":\"worker-1\"}"

  ok Accepted create operator EtcdAlarmDisarm "{${cp}}"
  ok Accepted create operator EtcdDefragment "{${cp}}"
  no "control plane" create operator EtcdDefragment "{${worker}}"
  no "cannot create resource" create operator EtcdForfeitLeadership "{${cp}}"
  ok cp-2 create admin EtcdForfeitLeadership "{${cp}}"
  ok Accepted create admin EtcdDowngrade "{${cp},\"action\":\"validate\",\"version\":\"3.6\"}"
  no "" create admin EtcdRemoval "{${cp},\"memberID\":\"00000000deadbeef\"}"
  no "cannot create resource" create operator EtcdRemoval "{${cp},\"memberID\":\"0000000000000003\"}"
  ok Accepted create admin EtcdRemoval "{${cp},\"memberID\":\"0000000000000003\"}"
  is "etcd members after the removal" "$(kubectl get etcdmembers -o name | wc -l | tr -d ' ')" 2
}

streams() {
  local target="target=198.51.100.7" capture="packetcaptures/worker-1/proxy?interface=eth0"

  ok '"summary"' raw operator "diagnostics/worker-1/proxy/ping?${target}&count=2"
  # kube-apiserver reads a parameter named timeout itself and would end the request after it
  ok '"summary"' raw operator "diagnostics/worker-1/proxy/ping?${target}&count=3&timeout=1s"
  ok '"reached"' raw operator "diagnostics/worker-1/proxy/traceroute?${target}"
  ok NOERROR raw operator "diagnostics/worker-1/proxy/resolve?name=registry.k8s.io"
  no count raw operator "diagnostics/worker-1/proxy/ping?${target}&count=abc"
  no orbidden raw reader "diagnostics/worker-1/proxy/ping?${target}"

  ok "kernel message 3" raw operator kernellogs/worker-1/log
  no orbidden raw reader kernellogs/worker-1/log
  still_runs 4 "${W}/follow" raw operator "kernellogs/worker-1/log?follow=true"
  ok "kernel message 5" cat "${W}/follow"

  raw operator "${capture}&maxDuration=3s" > "${W}/short.pcap"
  ok "Ethernet" tcpdump -nn -r "${W}/short.pcap"
  raw operator "${capture}&maxSize=100" > "${W}/small.pcap"
  is "size of a capture with maxSize=100" "$(wc -c < "${W}/small.pcap" | tr -d ' ')" 100
  no "interface" raw operator packetcaptures/worker-1/proxy
  no "not found" raw operator "packetcaptures/worker-1/proxy?interface=nope0"
  no "at most" raw operator "${capture}&maxDuration=10m1s"
  no orbidden raw reader "${capture}"

  for _ in 1 2 3; do raw operator "${capture}&maxDuration=5s" > /dev/null & done
  sleep 2
  no "too many concurrent" raw operator "${capture}"
  wait

  raw operator supportbundles/worker-1/archive > "${W}/bundle.zip"
  ok worker-1/service-logs/kubelet.log unzip -l "${W}/bundle.zip"
  no orbidden raw reader supportbundles/worker-1/archive
}

# kube-apiserver ends a usual request after 60 seconds
long_streams() {
  still_runs 65 "${W}/long-log" raw operator "kernellogs/worker-1/log?follow=true" &
  local log=$!
  still_runs 65 "${W}/long.pcap" raw operator "packetcaptures/worker-1/proxy?interface=eth0&maxDuration=2m" &
  local capture=$!
  ok '"summary"' raw operator "diagnostics/worker-1/proxy/ping?target=198.51.100.7&count=65"
  wait "${log}" "${capture}"

  # by now kube-apiserver has read the OpenAPI documents of nodeapi, and kubectl goes by them
  ok Accepted create operator Reboot '{"nodeName":"worker-1"}'
}

reads
actions
streams
[[ -z "${LONG:-}" ]] || long_streams

echo
if (( FAILED > 0 )); then echo "${FAILED} checks failed"; exit 1; fi
echo "all checks passed"
