#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
set -euo pipefail
root=$(git rev-parse --show-toplevel)
# shellcheck source=../../../kernel/upstream.env
source "$root/kernel/upstream.env"
export KERNEL_TOOLS_IMAGE KERNEL_LLVM_IMAGE KERNEL_BLDR_IMAGE
work=${1:?usage: prepare-source.sh <new build context> <amd64|arm64>}
arch=${2:?missing architecture}
[[ $arch == amd64 || $arch == arm64 ]] || exit 2
[[ ! -e $work ]] || { echo "build context already exists: $work" >&2; exit 2; }
mkdir -p "$work"
git -C "$work" init -q upstream
git -C "$work/upstream" remote add origin https://github.com/siderolabs/pkgs.git
git -C "$work/upstream" fetch --depth=1 origin "$KERNEL_PKGS_COMMIT"
git -C "$work/upstream" checkout --detach FETCH_HEAD
test "$(git -C "$work/upstream" rev-parse HEAD)" = "$KERNEL_PKGS_COMMIT"
cp "$root/kernel/Dockerfile" "$root/kernel/docker-bake.hcl" "$root/kernel/configure.sh" "$work/"
cp -R "$root/kernel/patches" "$work/patches"
python3 "$root/hack/heimdall/kernel/render-recipe.py" "$work" "$arch"
git -C "$work/upstream" show -s --format=%ct HEAD > "$work/source-date-epoch"
mkdir "$work/extension"
cp "$root/kernel/extensions/v4l2loopback/"{Dockerfile,manifest.yaml} "$work/extension/"
cp "$root/hack/heimdall/kernel/verify-module.py" "$work/extension/"
git -C "$work/extension" init -q v4l2loopback
git -C "$work/extension/v4l2loopback" remote add origin https://github.com/v4l2loopback/v4l2loopback.git
git -C "$work/extension/v4l2loopback" fetch --depth=1 origin "$V4L2LOOPBACK_COMMIT"
git -C "$work/extension/v4l2loopback" checkout --detach FETCH_HEAD
test "$(git -C "$work/extension/v4l2loopback" rev-parse HEAD)" = "$V4L2LOOPBACK_COMMIT"
