#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
"""Inventory naming references in a Git revision, without executing repository code."""

import argparse
import collections
import io
import json
import re
import subprocess
import tarfile

TOKEN = re.compile(r"[A-Za-z0-9_./:@+${}=-]*talos[A-Za-z0-9_./:@+${}=-]*", re.I)
NAMESPACE = re.compile(r'\b\w*Namespace\w*\s+(?:resource\.Namespace\s+)?=\s*([^\n]+)')
CATEGORIES = (
    "cosi-types", "cosi-namespaces", "api-groups", "labels-annotations",
    "kernel-args", "file-paths", "env-vars", "proto-packages", "grpc-metadata",
    "image-names", "go-modules", "strings",
)
DEPENDENCIES = {
    "cosi-types": "our-code;Sidero-talosctl;Terraform;CAPI;talm;Omni-client",
    "cosi-namespaces": "our-code;Sidero-talosctl;Terraform;CAPI;talm;Omni-client",
    "api-groups": "our-code;Sidero-talosctl;Terraform;CAPI;Omni-client",
    "labels-annotations": "our-code;CAPI;Omni-client;workloads",
    "kernel-args": "our-code;Terraform;CAPI;talhelper;PXE",
    "file-paths": "our-code;Sidero-talosctl;Terraform;talm;talhelper;Omni-client",
    "env-vars": "our-code;Sidero-talosctl;Terraform;talm;talhelper",
    "proto-packages": "our-code;Sidero-talosctl;Terraform;CAPI;talm;Omni-client",
    "grpc-metadata": "our-code;Sidero-talosctl;Terraform;CAPI;talm;Omni-client",
    "image-names": "our-code;Terraform;CAPI;talhelper;Omni-client",
    "go-modules": "our-code;Sidero-talosctl;Terraform;CAPI;talm;talhelper;Omni-client",
    "strings": "our-code;external-consumers-unresolved",
}


def categories(token, line, path):
    """Return overlapping review categories; these are candidates, not an AST."""
    result = set()
    low = token.lower()
    if re.search(r'[A-Z][A-Za-z]+\.[\w.]*talos\.dev', token):
        result.add("cosi-types")
    if "talos.dev" in low:
        result.add("api-groups")
        if re.search(r'talos\.dev/', low) or re.search(r'label|annotation|taint', line, re.I):
            result.add("labels-annotations")
    if "kernelparam" in line.lower() or re.match(r'talos\.(?!dev|resource)', low):
        result.add("kernel-args")
    if "talosconfig" in low or low.startswith(("/", "~", ".talos")) or "/talos/" in low:
        result.add("file-paths")
    if "TALOS" in token and re.fullmatch(r'[A-Z_][A-Z_0-9]*', token):
        result.add("env-vars")
    if low.startswith("talos.resource.") or (path.endswith(".proto") and "package " in line):
        result.add("proto-packages")
    if low == "talos" and ("runtime" in line.lower() or "metadata" in path):
        result.add("grpc-metadata")
    if any(part in low for part in ("ghcr.io/", "docker.io/", "factory.talos.dev/")) or re.search(r'image|registry|repository', line, re.I):
        result.add("image-names")
    if "github.com/siderolabs/talos" in low:
        result.add("go-modules")
    return sorted(result or {"strings"})


def inventory(revision):
    commit = subprocess.check_output(["git", "rev-parse", "--verify", revision + "^{commit}"], text=True).strip()
    archive = subprocess.check_output(["git", "archive", "--format=tar", commit])
    occurrences = collections.defaultdict(set)
    excluded = []
    binary = []
    scanned = 0
    with tarfile.open(fileobj=io.BytesIO(archive)) as tree:
        for member in tree:
            if not member.isfile():
                continue
            path = member.name
            if path.startswith("docs/design/0005-") or "inventory-naming" in path:
                excluded.append(path)
                continue
            scanned += 1
            for token in TOKEN.findall(path):
                occurrences[("file-paths", token)].add((path, 0))
            data = tree.extractfile(member).read()
            try:
                if b'\0' in data:
                    raise UnicodeError()
                contents = data.decode("utf-8")
            except UnicodeError:
                binary.append(path)
                continue
            for number, line in enumerate(contents.splitlines(), 1):
                for token in TOKEN.findall(line):
                    for category in categories(token, line, path):
                        occurrences[(category, token)].add((path, number))
                if path.startswith("pkg/machinery/resources/"):
                    for match in NAMESPACE.finditer(line):
                        occurrences[("cosi-namespaces", match.group(0).strip())].add((path, number))
    entries = []
    for (category, token), locations in sorted(occurrences.items()):
        entries.append({"category": category, "identifier": token,
                        "candidate_dependents": DEPENDENCIES[category],
                        "locations": [f"{path}:{line}" for path, line in sorted(locations)]})
    return {"$comment": "SPDX-License-Identifier: Apache-2.0; Copyright The HeimdallOS Authors.",
            "schema": 1, "source_commit": commit, "scanned_files": scanned,
            "scope": "All regular UTF-8 tracked files at source_commit, including generated code, tests and docs. Path references use line 0. Namespace declarations also include names without Talos.",
            "limitations": "Lexical candidate inventory, not semantic dependency proof. Computed names, non-UTF-8 contents, submodules and external consumer repositories need separate review. Categories overlap; fallback strings are deliberately retained. Candidate dependents are category-based review routing, not verified integrations.",
            "excluded_self": sorted(excluded), "binary_or_non_utf8": sorted(binary),
            "category_counts": {key: sum(e["category"] == key for e in entries) for key in CATEGORIES},
            "entries": entries}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--revision", default="HEAD", help="Git commit to scan (default: HEAD)")
    args = parser.parse_args()
    print(json.dumps(inventory(args.revision), indent=2, ensure_ascii=False))


if __name__ == "__main__":
    main()
