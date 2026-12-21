#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
#
# Creates the buildx builder that the e2e-qemu and release workflows build
# with, or reuses the one an earlier run left on the runner.
#
# The builder is kept between runs, so a second run on the same runner does
# not build everything from scratch. Its build cache must not fill the disk,
# though: a full build of the kernel, initramfs and installer adds about
# 20 GB of cache within minutes, and the QEMU cluster and the local registry
# need their own space on the same disk. A prune at the end of the job comes
# too late for that, so the builder collects its own garbage after every
# build: it keeps its cache under BUILD_CACHE_MAX and removes cache whenever
# less than BUILD_MIN_FREE is free on the disk. Cache that the running build
# uses is never removed.
#
# A builder created with other settings, or by a version of this script
# that set none, is removed and created again; that drops its cache once.
#
# The builder shares the network of the runner. The docker bridge of our
# runners has an MTU of 1500, while the network interface of the runner VM
# has 1400, so a builder on the bridge lost the large packets of a TLS
# handshake with a registry, and its image lookups timed out now and then.
#
# Environment:
#   BUILDER               builder name (required)
#   LOCAL_REGISTRY        plain HTTP registry the build pushes to (optional)
#   INSECURE_ENTITLEMENTS space-separated entitlements the builder allows,
#                         such as security.insecure for the unit tests
#                         (optional)
#   BUILD_CACHE_MAX       most build cache to keep (default 15GB)
#   BUILD_CACHE_RESERVED  cache that garbage collection always keeps
#                         (default 5GB)
#   BUILD_MIN_FREE        free space to leave on the disk (default 25GB)
#
# Usage: hack/heimdall/setup-builder.sh

set -euo pipefail

: "${BUILDER:?BUILDER must name the buildx builder}"
: "${LOCAL_REGISTRY:=}"
: "${INSECURE_ENTITLEMENTS:=}"
BUILD_CACHE_MAX="${BUILD_CACHE_MAX:-15GB}"
BUILD_CACHE_RESERVED="${BUILD_CACHE_RESERVED:-5GB}"
BUILD_MIN_FREE="${BUILD_MIN_FREE:-25GB}"

for size in "${BUILD_CACHE_MAX}" "${BUILD_CACHE_RESERVED}" "${BUILD_MIN_FREE}"; do
  if [[ ! "${size}" =~ ^[0-9]+GB$ ]]; then
    echo "setup-builder: ${size} is not a size in GB, such as 15GB" >&2
    exit 1
  fi
done

config="${RUNNER_TEMP:-/tmp}/buildkitd-${BUILDER}.toml"
: > "${config}"
if [[ -n "${LOCAL_REGISTRY}" ]]; then
  cat >> "${config}" <<EOF
[registry."${LOCAL_REGISTRY}"]
  http = true
  insecure = true

EOF
fi
cat >> "${config}" <<EOF
[worker.oci]
  gc = true
  reservedSpace = "${BUILD_CACHE_RESERVED}"
  maxUsedSpace = "${BUILD_CACHE_MAX}"
  minFreeSpace = "${BUILD_MIN_FREE}"
EOF

# buildx copies the configuration into the builder container and rewrites
# it there, so the settings are compared line by line, not as a file.
has_settings() {
  local container="buildx_buildkit_${BUILDER}0" running
  running="$(docker exec "${container}" cat /etc/buildkit/buildkitd.toml 2>/dev/null)" || return 1
  grep -Fq "maxUsedSpace = \"${BUILD_CACHE_MAX}\"" <<<"${running}" &&
    grep -Fq "reservedSpace = \"${BUILD_CACHE_RESERVED}\"" <<<"${running}" &&
    grep -Fq "minFreeSpace = \"${BUILD_MIN_FREE}\"" <<<"${running}" &&
    { [[ -z "${LOCAL_REGISTRY}" ]] || grep -Fq "[registry.\"${LOCAL_REGISTRY}\"]" <<<"${running}"; } &&
    has_entitlements
}

# The entitlements are flags of the daemon, not part of its configuration
# file; buildx inspect shows them.
daemon_flags=()
for entitlement in ${INSECURE_ENTITLEMENTS}; do
  daemon_flags+=(--allow-insecure-entitlement "${entitlement}")
done

has_entitlements() {
  local flags entitlement
  flags="$(docker buildx inspect "${BUILDER}" 2>/dev/null | sed -n 's/^BuildKit daemon flags:[[:space:]]*//p')"
  for entitlement in ${INSECURE_ENTITLEMENTS}; do
    grep -Fq -- "--allow-insecure-entitlement ${entitlement}" <<<"${flags}" || return 1
  done
}

if docker buildx inspect "${BUILDER}" >/dev/null 2>&1; then
  # A stopped builder has no running container to compare; start it first.
  docker buildx inspect --bootstrap "${BUILDER}" >/dev/null 2>&1 || true
  if ! has_settings; then
    echo "setup-builder: builder ${BUILDER} has other cache limits; creating it again"
    docker buildx rm --force "${BUILDER}"
  fi
fi

if ! docker buildx inspect "${BUILDER}" >/dev/null 2>&1; then
  create_args=(--name "${BUILDER}" --driver docker-container
    --driver-opt network=host --buildkitd-config "${config}")
  if ((${#daemon_flags[@]} > 0)); then
    create_args+=(--buildkitd-flags "${daemon_flags[*]}")
  fi
  docker buildx create "${create_args[@]}"
fi

docker buildx use "${BUILDER}"
docker buildx inspect --bootstrap "${BUILDER}"

if ! has_settings; then
  echo "setup-builder: builder ${BUILDER} did not take the settings from ${config} and INSECURE_ENTITLEMENTS" >&2
  exit 1
fi
echo "setup-builder: builder ${BUILDER} keeps at most ${BUILD_CACHE_MAX} of build cache and leaves ${BUILD_MIN_FREE} free"
