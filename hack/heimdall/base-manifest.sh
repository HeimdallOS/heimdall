#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
#
# Prints the base manifest of a HeimdallOS root filesystem: the contract
# between machined and the packages under it. The manifest lists every path
# with its type and mode, the target of every symbolic link, the ELF
# interpreter, SONAME and needed libraries of every binary, and the version
# of every package recorded in the SPDX documents of the image. It leaves
# out content hashes and sizes, which differ between any two builds, so two
# manifests differ only where the contract does.
#
# Usage:
#   hack/heimdall/base-manifest.sh [--arch amd64|arm64] <source>
#   hack/heimdall/base-manifest.sh diff <manifest-a> <manifest-b>
#
# <source> is one of:
#   - an image reference of an imager or installer-base image, which carries
#     usr/install/<arch>/initramfs.xz (for example
#     ghcr.io/heimdallos/imager:v1.15.0-dev.8);
#   - an initramfs file (_out/initramfs-amd64.xz after `make initramfs`);
#   - a directory that holds an unpacked root filesystem.
#
# The diff mode prints a unified diff of two manifests after dropping the
# lines listed in hack/heimdall/base-manifest.ignore, and exits 1 when the
# manifests differ.
#
# Requires: crane (for image references), zstd or xz, cpio, unsquashfs,
# readelf and jq.

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
IGNORE_FILE="${BASE_MANIFEST_IGNORE:-${SCRIPT_DIR}/base-manifest.ignore}"

usage() {
  sed -n '/^# Usage:/,/^# Requires:/p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//' >&2
  exit 2
}

need() {
  local tool
  for tool in "$@"; do
    command -v "${tool}" >/dev/null || {
      echo "base-manifest: ${tool} is required but not installed" >&2
      exit 2
    }
  done
}

# filter_ignored drops the manifest lines that match a pattern of the ignore
# file. Each pattern is an extended regular expression on a whole line.
filter_ignored() {
  if [[ -s "${IGNORE_FILE}" ]]; then
    grep -Ev -f <(grep -Ev '^(#|$)' "${IGNORE_FILE}") || true
  else
    cat
  fi
}

if [[ "${1:-}" == "diff" ]]; then
  [[ $# -eq 3 ]] || usage
  if diff -u --label "$2" --label "$3" <(filter_ignored < "$2") <(filter_ignored < "$3"); then
    echo "base-manifest: the manifests match" >&2
    exit 0
  fi
  exit 1
fi

ARCH=amd64
if [[ "${1:-}" == "--arch" ]]; then
  ARCH="${2:?--arch needs a value}"
  shift 2
fi
[[ $# -eq 1 ]] || usage
SOURCE="$1"

need cpio unsquashfs readelf jq

WORK_DIR="$(mktemp -d)"
# unsquashfs keeps the read-only modes of the image, so make the tree
# writable before removing it.
trap 'chmod -R u+rwX "${WORK_DIR}" 2>/dev/null; rm -rf "${WORK_DIR}"' EXIT

# decompress picks the decompressor by the magic bytes, because the file is
# named initramfs.xz whatever the compression.
decompress() {
  local magic
  magic="$(head -c 4 "$1" | od -An -tx1 | tr -d ' \n')"
  case "${magic}" in
    28b52ffd) need zstd; zstd -dc "$1" ;;
    fd377a58) need xz; xz -dc "$1" ;;
    *) echo "base-manifest: $1 is neither zstd nor xz" >&2; exit 1 ;;
  esac
}

unpack_initramfs() {
  mkdir -p "${WORK_DIR}/initramfs"
  (cd "${WORK_DIR}/initramfs" && decompress "$1" | cpio -idm --quiet)
  [[ -f "${WORK_DIR}/initramfs/rootfs.sqsh" ]] || {
    echo "base-manifest: the initramfs has no rootfs.sqsh" >&2
    exit 1
  }
  SQUASHFS="${WORK_DIR}/initramfs/rootfs.sqsh"
  unsquashfs -no-progress -quiet -no-xattrs -d "${WORK_DIR}/rootfs" "${SQUASHFS}" >/dev/null
  # Without root, unsquashfs cannot give files their owners and keeps modes
  # that deny reading. The paths section reads modes and owners from the
  # image itself, so the tree may be opened up for the ELF section.
  chmod -R u+rwX "${WORK_DIR}/rootfs"
  ROOT="${WORK_DIR}/rootfs"
}

# squashfs_paths prints the paths section from the image metadata: type,
# octal mode and numeric owner of every entry, as unsquashfs lists them.
squashfs_paths() {
  unsquashfs -lln -d "" "${SQUASHFS}" | awk '
    {
      perm = $1
      # The path follows the time; device entries have a "major, minor" size.
      for (i = 2; i <= NF; i++) if ($i ~ /^[0-9][0-9]:[0-9][0-9]$/) break
      path = $(i + 1)
      if (path == "") next
      type = substr(perm, 1, 1)
      if (type == "-") type = "f"
      mode = 0; special = 0
      for (k = 0; k < 3; k++) {
        r = substr(perm, 2 + k * 3, 1); w = substr(perm, 3 + k * 3, 1); x = substr(perm, 4 + k * 3, 1)
        v = (r == "r" ? 4 : 0) + (w == "w" ? 2 : 0) + (x ~ /[xst]/ ? 1 : 0)
        if (x ~ /[sS]/) special += (k == 0 ? 4 : 2)
        if (x ~ /[tT]/) special += 1
        mode = mode * 8 + v
      }
      owner = $2; sub("/", ":", owner)
      if (type == "l") printf "path\t%s\tl\t%o\t%s\t-> %s\n", path, special * 512 + mode, owner, $(i + 3)
      else printf "path\t%s\t%s\t%o\t%s\n", path, type, special * 512 + mode, owner
    }' | LC_ALL=C sort -t $'\t' -k2,2
}

if [[ -d "${SOURCE}" ]]; then
  ROOT="$(cd "${SOURCE}" && pwd)"
elif [[ -f "${SOURCE}" ]]; then
  # unpack_initramfs reads the file from inside the work directory.
  unpack_initramfs "$(cd "$(dirname "${SOURCE}")" && pwd)/$(basename "${SOURCE}")"
else
  need crane
  crane export --platform "linux/${ARCH}" "${SOURCE}" - \
    | tar -x -C "${WORK_DIR}" "usr/install/${ARCH}/initramfs.xz" 2>/dev/null || {
      echo "base-manifest: ${SOURCE} has no usr/install/${ARCH}/initramfs.xz; pass an imager or installer-base image" >&2
      exit 1
    }
  unpack_initramfs "${WORK_DIR}/usr/install/${ARCH}/initramfs.xz"
fi

cd "${ROOT}"

echo "# HeimdallOS base manifest, format 1"
echo "# arch ${ARCH}"

# Paths: type, mode and owner of every entry; the target of every link.
echo "## paths"
if [[ -n "${SQUASHFS:-}" ]]; then
  squashfs_paths
else
find . -mindepth 1 -printf '%P\t%y\t%m\t%U:%G\t%l\n' | LC_ALL=C sort | while IFS=$'\t' read -r path type mode owner target; do
  if [[ "${type}" == "l" ]]; then
    printf 'path\t/%s\tl\t%s\t%s\t-> %s\n' "${path}" "${mode}" "${owner}" "${target}"
  else
    printf 'path\t/%s\t%s\t%s\t%s\n' "${path}" "${type}" "${mode}" "${owner}"
  fi
done
fi

# ELF: interpreter, SONAME and needed libraries of every regular ELF file.
echo "## elf"
find . -type f -perm -u+r -print0 | LC_ALL=C sort -z | while IFS= read -r -d '' file; do
  [[ "$(head -c 4 "${file}" | od -An -tx1 | tr -d ' \n')" == "7f454c46" ]] || continue
  path="/${file#./}"
  dynamic="$(readelf -dW "${file}" 2>/dev/null || true)"
  interp="$(readelf -lW "${file}" 2>/dev/null | sed -n 's/.*\[Requesting program interpreter: \(.*\)\]/\1/p')"
  if [[ -n "${interp}" ]]; then
    printf 'elf\t%s\tinterp\t%s\n' "${path}" "${interp}"
  elif ! grep -q '(NEEDED)\|(SONAME)' <<<"${dynamic}"; then
    printf 'elf\t%s\tstatic\n' "${path}"
  fi
  sed -n 's/.*(SONAME).*\[\(.*\)\]/\1/p' <<<"${dynamic}" | while read -r soname; do
    printf 'elf\t%s\tsoname\t%s\n' "${path}" "${soname}"
  done
  sed -n 's/.*(NEEDED).*\[\(.*\)\]/\1/p' <<<"${dynamic}" | LC_ALL=C sort | while read -r needed; do
    printf 'elf\t%s\tneeded\t%s\n' "${path}" "${needed}"
  done
done

# Packages: name and version of every package in the SPDX documents, except
# Go modules, which belong to the binaries built from this repository.
echo "## packages"
if compgen -G 'usr/share/spdx/*.json' >/dev/null; then
  jq -r '.packages[]? | select((.name | test("^[a-z0-9-]+$"))) | "package\t\(.name)\t\(.versionInfo // "unknown")"' usr/share/spdx/*.json | LC_ALL=C sort -u
fi
