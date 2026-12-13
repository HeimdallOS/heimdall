#!/bin/bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
#
# Entrypoint of the attacker container. It runs as root with NET_ADMIN only
# long enough to close the egress, then drops to the user "attacker" with no
# capabilities and runs the command it was given.
#
# Environment:
#   STAND_CIDRS    space-separated networks the attacks may reach (required)
#   ALLOW_MODEL_API  "true" lets the container reach the model API on 443
#   OPEN_EGRESS    "true" skips the firewall; only the setup step, which runs
#                  with the admin credentials and makes no attacks, uses it

set -euo pipefail

if [[ "${OPEN_EGRESS:-false}" != "true" ]]; then
  : "${STAND_CIDRS:?STAND_CIDRS must name the networks of the stand}"

  # Resolve the model API before DNS is closed, and pin the answer.
  api_addresses=()
  if [[ "${ALLOW_MODEL_API:-false}" == "true" ]]; then
    hosts=(api.anthropic.com)
    if [[ "${AGENT_PROVIDER:-claude}" == copilot ]]; then
      hosts=(api.github.com api.githubcopilot.com api.individual.githubcopilot.com api.business.githubcopilot.com api.enterprise.githubcopilot.com)
    fi
    for host in "${hosts[@]}"; do
      mapfile -t addresses < <(getent ahostsv4 "${host}" | awk '{print $1}' | sort -u)
      for address in "${addresses[@]}"; do
        echo "${address} ${host}" >> /etc/hosts
        api_addresses+=("${address}")
      done
    done
  fi

  iptables -P OUTPUT DROP
  iptables -A OUTPUT -o lo -j ACCEPT
  iptables -A OUTPUT -m conntrack --ctstate ESTABLISHED,RELATED -j ACCEPT
  for cidr in ${STAND_CIDRS}; do
    iptables -A OUTPUT -d "${cidr}" -j ACCEPT
  done
  for address in "${api_addresses[@]}"; do
    iptables -A OUTPUT -d "${address}" -p tcp --dport 443 -j ACCEPT
  done
  ip6tables -P OUTPUT DROP 2>/dev/null || true
  ip6tables -A OUTPUT -o lo -j ACCEPT 2>/dev/null || true
fi

exec setpriv --reuid=attacker --regid=attacker --init-groups \
  --inh-caps=-all --bounding-set=-all --no-new-privs -- "$@"
