#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
"""Check admission defaults and explicit restricted policy without starting pods."""

import json
from pathlib import Path
import subprocess
import sys
import uuid


def kubectl(*args, manifest=None):
    return subprocess.run(
        ["kubectl", "--request-timeout=30s", *args],
        input=json.dumps(manifest) if manifest else None,
        text=True, capture_output=True, timeout=45, check=False,
    )


def check(directory):
    namespace = "compliance-pss-" + uuid.uuid4().hex[:12]
    results = []
    created = False
    try:
        result = kubectl("create", "namespace", namespace)
        if result.returncode:
            raise RuntimeError(result.stderr)
        created = True
        pod = {
            "apiVersion": "v1", "kind": "Pod",
            "metadata": {"name": "probe", "namespace": namespace},
            "spec": {"containers": [{"name": "probe", "image": "registry.k8s.io/pause:3.10"}]},
        }
        # A baseline pod lacking restricted settings must be admitted, with
        # a restricted warning. This distinguishes the two default levels.
        cases = [("default accepts baseline and warns restricted", True, "warn"),
                 ("default refuses privileged", False, "baseline"),
                 ("restricted refuses privileged", False, "restricted"),
                 ("restricted accepts compliant pod", True, "")]
        for index, (name, accepted, policy) in enumerate(cases):
            container = pod["spec"]["containers"][0]
            if index == 1:
                container["securityContext"] = {"privileged": True}
            if index == 2:
                labelled = kubectl("label", "namespace", namespace,
                                   "pod-security.kubernetes.io/enforce=restricted")
                if labelled.returncode:
                    raise RuntimeError(labelled.stderr)
            if index == 3:
                container["securityContext"] = {
                    "allowPrivilegeEscalation": False,
                    "capabilities": {"drop": ["ALL"]},
                    "runAsNonRoot": True,
                    "seccompProfile": {"type": "RuntimeDefault"},
                }
            result = kubectl("create", "--dry-run=server", "-f", "-", manifest=pod)
            valid = (result.returncode == 0) == accepted
            if policy == "warn":
                valid = valid and "Warning:" in result.stderr and 'restricted:' in result.stderr
            elif not accepted:
                valid = valid and "violates PodSecurity" in result.stderr and policy + ":" in result.stderr
            results.append({"name": name, "passed": valid,
                            "stdout": result.stdout, "stderr": result.stderr})
            print(f"{'PASS' if valid else 'FAIL'}: {name}")
    except (RuntimeError, subprocess.TimeoutExpired) as error:
        results.append({"name": "admission check infrastructure", "passed": False, "error": str(error)})
    finally:
        if created:
            result = kubectl("delete", "namespace", namespace, "--wait=false")
            if result.returncode:
                results.append({"name": "namespace cleanup", "passed": False, "error": result.stderr})
        directory.mkdir(parents=True, exist_ok=True)
        (directory / "results.json").write_text(json.dumps(results, indent=2) + "\n")
    return 0 if len(results) == 4 and all(r["passed"] for r in results) else 1


if __name__ == "__main__":
    sys.exit(check(Path(sys.argv[1])))
