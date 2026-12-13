#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
set -euo pipefail
export PLATFORM=linux/amd64 USERNAME=heimdallos
export TAG="$(cat pkg/machinery/gendata/data/tag)"
export ABBREV_TAG="${TAG}"
export DOCKER_CONFIG="${RUNNER_TEMP:?}/heimdall-repro-auth-${GITHUB_RUN_ID:?}"
mkdir -p "${DOCKER_CONFIG}"
export SHA="$(git rev-parse --short=8 HEAD)"
export SOURCE_DATE_EPOCH="$(git log -1 --format=%ct)"
registry="heimdall-repro-${GITHUB_RUN_ID}-${GITHUB_RUN_ATTEMPT}"
export BUILDER="${registry}-builder"
cleanup() {
  docker buildx rm "${BUILDER}" || true
  docker rm -fv "${registry}" || true
  sudo rm -rf _out
  rm -rf "${DOCKER_CONFIG}" "${RUNNER_TEMP}/${registry}.toml" "${RUNNER_TEMP}/${registry}-bin"
}
trap cleanup EXIT
mkdir -p evidence
hack/heimdall/install-ci-tools.sh "${RUNNER_TEMP}/${registry}-bin"
export PATH="${RUNNER_TEMP}/${registry}-bin:${PATH}"
docker run -d --name "${registry}" -p 127.0.0.1::5000 registry:2
export IMAGE_REGISTRY="$(docker port "${registry}" 5000/tcp)"
cat > "${RUNNER_TEMP}/${registry}.toml" <<CONFIG
[registry."${IMAGE_REGISTRY}"]
  http = true
  insecure = true
CONFIG
docker buildx create --name "${BUILDER}" --driver docker-container \
  --driver-opt network=host --buildkitd-config "${RUNNER_TEMP}/${registry}.toml"
docker buildx use "${BUILDER}"
docker buildx inspect --bootstrap
make kernel initramfs
make installer-base imager PUSH=true
make installer
image="${IMAGE_REGISTRY}/${USERNAME}/installer:${TAG}"
crane digest "${image}" > evidence/installer.digest
crane pull --platform linux/amd64 "${image}" evidence/installer.tar
cp _out/initramfs-amd64.xz evidence/
(cd evidence && sha256sum initramfs-amd64.xz > initramfs.digest)
printf '%s\n' "${RUNNER_NAME:?}" > evidence/runner.txt
git rev-parse HEAD > evidence/commit.txt
