#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
"""Generate the alias table from the feature inventory. Requires PyYAML."""

import argparse
import json
from pathlib import Path

import yaml

ROOT = Path(__file__).resolve().parents[2]
SUPPORTED = {
    "upgrade": {"context", "nodes", "image", "preserve", "stage", "force", "reboot-mode"},
    "apply-config": {"context", "nodes", "file", "mode", "dry-run", "timeout"},
    "config contexts": set(),
    "config context": set(),
    "get": {"context", "nodes", "output"},
    "service": {"context", "nodes"},
    "etcd members": {"context", "nodes"},
    "logs": {"context", "nodes", "follow", "tail"},
    "reboot": {"context", "nodes", "mode"},
    "reset": {
        "context", "nodes", "dry-run", "force-quorum-loss", "graceful",
        "reboot", "system-labels-to-wipe", "user-disks-to-wipe", "wipe-mode",
    },
}
REJECT = "No node API equivalent is implemented; use the upstream talosctl for this operation."
FLAG_REJECT = "This option has no translation; use the upstream talosctl when this option is required."
CONNECTION_REJECT = "Use KUBECONFIG and --context with credentials for the node API instead."


def generate():
    inventory = yaml.safe_load((ROOT / "tests/inventory/inventory.yaml").read_text())
    commands = {item["name"]: item for item in inventory["categories"]["talosctl_command"]}
    entries = []
    for command in inventory["categories"]["talosctl_command"]:
        path = command["name"].removeprefix("talosctl").strip()
        flags = {}
        inherited = set(command.get("flags", []))
        parent = command["name"]
        while " " in parent:
            parent = parent.rsplit(" ", 1)[0]
            inherited.update(commands[parent].get("flags", []))
        for flag in sorted(inherited):
            name = flag.removeprefix("--")
            reason = "" if name in SUPPORTED.get(path, set()) else FLAG_REJECT
            if name in {"talosconfig", "endpoints", "insecure", "cert-fingerprint", "cluster", "siderov1-keys-dir"}:
                reason = CONNECTION_REJECT
            flags[flag] = reason
        entry = {"path": path, "flags": flags}
        if command.get("aliases"):
            entry["aliases"] = command["aliases"]
        if command.get("hidden"):
            entry["hidden"] = True
        if path not in SUPPORTED:
            entry["reject"] = REJECT
        if path in {"cluster", "cluster create", "cluster create dev", "cluster create qemu", "cluster destroy", "cluster show"}:
            entry.pop("reject", None)
            entry["delegate"] = "heimdall-qemu"
            entry["flags"] = {flag: "" for flag in flags}
            for flag in flags:
                if flag.startswith("--image-cache-"):
                    entry["flags"][flag] = "Use upstream-talosctl cluster create for image cache serving."
            if "--remote-endpoint" in flags:
                entry["flags"]["--remote-endpoint"] = "Run heimdall-qemu locally; a remote provisioning service is not supported."
        entries.append(entry)
    entries.sort(key=lambda entry: entry["path"])
    covered = {
        "talosctl" + ("." + entry["path"].replace(" ", ".") if entry["path"] else "") + "." + flag
        for entry in entries for flag in entry["flags"]
    }
    missing = {
        item["id"] for item in inventory["categories"]["talosctl_flag"]
    } - covered
    if missing:
        raise ValueError("Inventory flags absent from command entries: " + ", ".join(sorted(missing)))
    return json.dumps(entries, indent=2, sort_keys=True) + "\n"


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--check", action="store_true")
    args = parser.parse_args()
    target = ROOT / "cmd/heimdall-talosctl/translations.json"
    generated = generate()
    if args.check:
        if not target.exists() or target.read_text() != generated:
            parser.exit(1, "Alias table differs from inventory; run hack/heimdall/generate-alias.py and review the translations and rejections.\n")
    else:
        target.write_text(generated)


if __name__ == "__main__":
    main()
