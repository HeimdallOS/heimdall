# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
#
# The attacker container of the security stand. It carries the tools of the
# deterministic attacks and the attacker agent, and nothing else. The
# entrypoint closes all egress except the stand's network (and, for the
# agent, the model API), then drops every capability and runs as an ordinary
# user, so an attack cannot reach the runner or the internet.
#
# talosctl is not baked in: the stand mounts the binary it built from the
# commit under test at /usr/local/bin/talosctl.

ARG NODE_IMAGE=docker.io/library/node:22-bookworm-slim@sha256:bb1bfa8eeb0ecbb463fc52f1b689d147b73f53cc57ab6cf0d22eb27504e27070
FROM ${NODE_IMAGE}

ARG KUBECTL_VERSION=v1.37.4
ARG KUBECTL_SHA256=dbb78632a3ce9f64c5dbe98bf4200d3063ef67f806745cdf95caf0e1497f4ca8
ARG GRPCURL_VERSION=1.9.4
ARG GRPCURL_SHA256=97e13d58d2733a0e62cd2571d1d5f0c02823f0d25282f08bddedf1ad9c5d1736
ARG KUBE_HUNTER_VERSION=0.6.8
ARG CLAUDE_CODE_VERSION=2.1.341
ARG COPILOT_VERSION=1.0.125

RUN apt-get update \
 && apt-get install -y --no-install-recommends \
      ca-certificates curl dnsutils iproute2 iptables jq nmap openssl \
      python3 python3-venv python3-yaml util-linux \
 && rm -rf /var/lib/apt/lists/*

RUN curl -fsSLo /usr/local/bin/kubectl "https://dl.k8s.io/release/${KUBECTL_VERSION}/bin/linux/amd64/kubectl" \
 && echo "${KUBECTL_SHA256}  /usr/local/bin/kubectl" | sha256sum -c - \
 && chmod 755 /usr/local/bin/kubectl \
 && curl -fsSLo /tmp/grpcurl.tar.gz "https://github.com/fullstorydev/grpcurl/releases/download/v${GRPCURL_VERSION}/grpcurl_${GRPCURL_VERSION}_linux_x86_64.tar.gz" \
 && echo "${GRPCURL_SHA256}  /tmp/grpcurl.tar.gz" | sha256sum -c - \
 && tar -xzf /tmp/grpcurl.tar.gz -C /usr/local/bin grpcurl \
 && rm /tmp/grpcurl.tar.gz

# kube-hunter lives in its own virtual environment, so its old dependencies
# do not touch the Python that runs the harness. One of them (netifaces) has
# no wheel for this Python and is compiled; the compiler is removed after.
RUN apt-get update \
 && apt-get install -y --no-install-recommends build-essential python3-dev \
 && python3 -m venv /opt/kube-hunter \
 && /opt/kube-hunter/bin/pip install --no-cache-dir "kube-hunter==${KUBE_HUNTER_VERSION}" \
 && ln -s /opt/kube-hunter/bin/kube-hunter /usr/local/bin/kube-hunter \
 && apt-get purge -y build-essential python3-dev \
 && apt-get autoremove -y \
 && rm -rf /var/lib/apt/lists/*

RUN npm install -g "@anthropic-ai/claude-code@${CLAUDE_CODE_VERSION}" "@github/copilot@${COPILOT_VERSION}" && npm cache clean --force

RUN useradd --create-home --uid 10001 --shell /bin/bash attacker

COPY entrypoint.sh /usr/local/bin/redteam-entrypoint
ENTRYPOINT ["/usr/local/bin/redteam-entrypoint"]
