#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
set -euo pipefail
root=$(git rev-parse --show-toplevel)
# shellcheck source=../../../kernel/upstream.env
source "$root/kernel/upstream.env"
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
