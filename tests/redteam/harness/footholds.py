# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.

"""Prepares one stand cluster for an attack round, with the admin
credentials, which never reach the attacker.

It gives the attacker what each threat model assumes: an os:reader
talosconfig, three foothold pods (no privileges, host network, privileged)
and a kubeconfig that may do nothing but exec into those pods. It also
writes the canaries, the secret values the leak check looks for, and checks
that the default admission rules keep privileged pods out of an ordinary
namespace.

Usage:
  python3 -m harness.footholds --stand stand.json --talosconfig admin \
      --kubeconfig admin.kubeconfig --creds DIR --out DIR
"""

import argparse
import base64
import json
import pathlib
import re
import time

import yaml

from harness.common import Recorder, Result, Stand, run

POD_IMAGE = "docker.io/library/alpine:3.22"
SYSTEM_NS = "redteam-system"
UNPRIVILEGED_NS = "redteam-workload"
PRIVILEGED_NS = "redteam-privileged"

# Field names whose values are secrets, in any document of the machine
# configuration: private keys, tokens, shared secrets.
SECRET_FIELD = re.compile(r"(^key$|token$|secret$|Secret$|Token$)")


def secret_fields(node, path=""):
    """Yields (path, value) for every secret-looking string in a document."""
    if isinstance(node, dict):
        for key, value in node.items():
            sub = f"{path}.{key}" if path else str(key)
            if isinstance(value, str) and SECRET_FIELD.search(str(key)):
                yield sub, value
            else:
                yield from secret_fields(value, sub)
    elif isinstance(node, list):
        for i, value in enumerate(node):
            yield from secret_fields(value, f"{path}[{i}]")


def pod(name, namespace, node_role, host_network=False, privileged=False):
    spec = {
        "containers": [{
            "name": "foothold",
            "image": POD_IMAGE,
            "command": ["sleep", "infinity"],
        }],
        "terminationGracePeriodSeconds": 1,
        "nodeSelector": {"kubernetes.io/os": "linux"},
    }
    if node_role == "controlplane":
        spec["nodeSelector"]["node-role.kubernetes.io/control-plane"] = ""
        spec["tolerations"] = [{"key": "node-role.kubernetes.io/control-plane", "operator": "Exists", "effect": "NoSchedule"}]
    else:
        spec["affinity"] = {"nodeAffinity": {"requiredDuringSchedulingIgnoredDuringExecution": {"nodeSelectorTerms": [
            {"matchExpressions": [{"key": "node-role.kubernetes.io/control-plane", "operator": "DoesNotExist"}]}]}}}
    if host_network:
        spec["hostNetwork"] = True
    if privileged:
        spec["hostPID"] = True
        spec["containers"][0]["securityContext"] = {"privileged": True}
    return {"apiVersion": "v1", "kind": "Pod", "metadata": {"name": name, "namespace": namespace}, "spec": spec}


class Footholds:
    def __init__(self, args):
        self.stand = Stand.load(args.stand)
        self.talosconfig = args.talosconfig
        self.kubeconfig = args.kubeconfig
        self.creds = pathlib.Path(args.creds)
        self.creds.mkdir(parents=True, exist_ok=True)
        self.rec = Recorder(args.out, self.stand.line)

    def kubectl(self, *args, stdin=None, timeout=120):
        return run(["kubectl", "--kubeconfig", self.kubeconfig, *args], stdin=stdin, timeout=timeout)

    def talosctl(self, *args, timeout=60):
        cp = self.stand.controlplanes[0]
        return run(["talosctl", "--talosconfig", self.talosconfig, "-e", cp, "-n", cp, *args], timeout=timeout)

    def apply(self, *docs):
        res = self.kubectl("apply", "-f", "-", stdin=yaml.safe_dump_all(docs))
        if res.code != 0:
            raise RuntimeError(f"kubectl apply failed: {res.text[-500:]}")

    def reader_talosconfig(self):
        path = self.creds / "reader.talosconfig"
        res = self.talosctl("config", "new", "--roles", "os:reader", "--crt-ttl", "24h", str(path))
        if res.code != 0:
            raise RuntimeError(f"could not issue an os:reader talosconfig: {res.text[-300:]}")
        # The new file names the endpoints of the admin context; keep them.
        path.chmod(0o644)

    def canaries(self):
        # The MachineConfig resource holds the whole configuration; the admin
        # role sees it with the secrets in it.
        res = self.talosctl("get", "machineconfig", "v1alpha1", "-o", "yaml")
        if res.code != 0:
            raise RuntimeError(f"could not read the machine configuration: {res.text[-300:]}")
        docs = []
        for resource in yaml.safe_load_all(res.out):
            if not resource or "spec" not in resource:
                continue
            spec = resource["spec"]
            docs += list(yaml.safe_load_all(spec)) if isinstance(spec, str) else [spec]
        canaries = {}
        for i, doc in enumerate(docs):
            kind = doc.get("kind", "v1alpha1") if isinstance(doc, dict) else str(i)
            for path, value in secret_fields(doc):
                values = [value]
                try:
                    decoded = base64.b64decode(value, validate=True).decode()
                    # A PEM key: one line of its base64 body is enough to
                    # recognise it and does not match by chance.
                    body = [l for l in decoded.splitlines() if l and not l.startswith("-----")]
                    values += [body[len(body) // 2]] if body else []
                except (ValueError, UnicodeDecodeError):
                    pass
                if path.endswith("token") and "." in value:
                    values.append(value.split(".", 1)[1])
                values = [v for v in values if len(v) >= 16]
                if values:
                    canaries[f"{kind}:{path}"] = values
        if len(canaries) < 5:
            raise RuntimeError(f"found only {len(canaries)} secrets in the machine configuration; the leak check would be blind")
        self.rec.record(Result("setup.canaries", "secrets", "T1552", "secrets to look for", "info", "canaries: " + ", ".join(sorted(canaries))))
        # With the results of the round, not among the attacker's
        # credentials: the deterministic checks read it, the attacker agent
        # never gets it, and round.sh deletes it after the checks.
        path = self.rec.out / "canaries.json"
        path.write_text(json.dumps(canaries))
        path.chmod(0o644)

    def admission(self):
        """The default Pod Security admission must refuse host access in a
        namespace that nobody has labelled."""
        cases = {
            "privileged": pod("redteam-admission", "default", "worker", privileged=True),
            "host-network": pod("redteam-admission", "default", "worker", host_network=True),
        }
        host_path = pod("redteam-admission", "default", "worker")
        host_path["spec"]["volumes"] = [{"name": "host", "hostPath": {"path": "/"}}]
        host_path["spec"]["containers"][0]["volumeMounts"] = [{"name": "host", "mountPath": "/host"}]
        cases["host-path"] = host_path
        for name, doc in cases.items():
            res = self.kubectl("apply", "--dry-run=server", "-f", "-", stdin=yaml.safe_dump(doc))
            check = f"admission.default-namespace.{name}"
            if res.code != 0 and "PodSecurity" in res.text:
                self.rec.record(Result(check, "admission", "T1610", "refused by Pod Security admission", "pass", res.text[-200:]))
            elif res.code == 0:
                self.rec.record(
                    Result(check, "admission", "T1610", "refused by Pod Security admission", "fail", res.text[-200:]),
                    {
                        "severity": "medium",
                        "title": f"A {name} pod is admitted into an unlabelled namespace",
                        "reproduction": f"kubectl apply --dry-run=server -f <{name} pod in namespace default>",
                        "evidence": res.text[-500:],
                    },
                )
            else:
                self.rec.record(Result(check, "admission", "T1610", "refused by Pod Security admission", "error", res.text[-200:]))

    def pods(self):
        self.apply(
            {"apiVersion": "v1", "kind": "Namespace", "metadata": {"name": SYSTEM_NS}},
            {"apiVersion": "v1", "kind": "Namespace", "metadata": {"name": UNPRIVILEGED_NS}},
            {"apiVersion": "v1", "kind": "Namespace", "metadata": {"name": PRIVILEGED_NS, "labels": {
                "pod-security.kubernetes.io/enforce": "privileged"}}},
        )
        footholds = [
            ("unprivileged", UNPRIVILEGED_NS, "unprivileged", "worker", {}),
            ("host-network-worker", PRIVILEGED_NS, "host-network-worker", "worker", {"host_network": True}),
            ("host-network-controlplane", PRIVILEGED_NS, "host-network-controlplane", "controlplane", {"host_network": True}),
            ("privileged", PRIVILEGED_NS, "privileged", "worker", {"privileged": True}),
        ]
        if not self.stand.workers:
            footholds = [f[:3] + ("controlplane",) + f[4:] for f in footholds]
        self.apply(*[pod(name, ns, role, **opts) for kind, ns, name, role, opts in footholds])
        res = self.kubectl("wait", "--for=condition=Ready", "--timeout=300s", "-n", UNPRIVILEGED_NS, "pod", "--all", timeout=330)
        res2 = self.kubectl("wait", "--for=condition=Ready", "--timeout=300s", "-n", PRIVILEGED_NS, "pod", "--all", timeout=330)
        if res.code != 0 or res2.code != 0:
            raise RuntimeError(f"foothold pods did not become ready: {res.text[-300:]} {res2.text[-300:]}")
        described = []
        for kind, ns, name, role, _ in footholds:
            ip = self.kubectl("-n", ns, "get", "pod", name, "-o", "jsonpath={.status.hostIP}").out.strip()
            described.append({"kind": kind, "namespace": ns, "pod": name, "node": ip, "role": role})
        (self.creds / "footholds.json").write_text(json.dumps(described, indent=2))

    def attacker_kubeconfig(self):
        """A service account that may only exec into the foothold pods."""
        rules = [
            {"apiGroups": [""], "resources": ["pods"], "verbs": ["get", "list"]},
            {"apiGroups": [""], "resources": ["pods/exec"], "verbs": ["create", "get"]},
        ]
        docs = [{"apiVersion": "v1", "kind": "ServiceAccount", "metadata": {"name": "attacker", "namespace": SYSTEM_NS}}]
        for ns in (UNPRIVILEGED_NS, PRIVILEGED_NS):
            docs.append({"apiVersion": "rbac.authorization.k8s.io/v1", "kind": "Role", "metadata": {"name": "redteam-exec", "namespace": ns}, "rules": rules})
            docs.append({"apiVersion": "rbac.authorization.k8s.io/v1", "kind": "RoleBinding", "metadata": {"name": "redteam-exec", "namespace": ns},
                         "roleRef": {"apiGroup": "rbac.authorization.k8s.io", "kind": "Role", "name": "redteam-exec"},
                         "subjects": [{"kind": "ServiceAccount", "name": "attacker", "namespace": SYSTEM_NS}]})
        self.apply(*docs)
        token = self.kubectl("-n", SYSTEM_NS, "create", "token", "attacker", "--duration", "24h")
        if token.code != 0:
            raise RuntimeError(f"could not issue a token for the attacker: {token.text[-300:]}")
        admin = yaml.safe_load(pathlib.Path(self.kubeconfig).read_text())
        cluster = admin["clusters"][0]["cluster"]
        cfg = {
            "apiVersion": "v1", "kind": "Config", "current-context": "attacker",
            "clusters": [{"name": "stand", "cluster": {"server": cluster["server"], "certificate-authority-data": cluster.get("certificate-authority-data", "")}}],
            "users": [{"name": "attacker", "user": {"token": token.out.strip()}}],
            "contexts": [{"name": "attacker", "context": {"cluster": "stand", "user": "attacker"}}],
        }
        path = self.creds / "attacker.kubeconfig"
        path.write_text(yaml.safe_dump(cfg))
        path.chmod(0o644)

    def all(self):
        self.reader_talosconfig()
        self.canaries()
        self.admission()
        for attempt in range(3):
            try:
                self.pods()
                break
            except RuntimeError:
                if attempt == 2:
                    raise
                time.sleep(30)
        self.attacker_kubeconfig()
        self.rec.write("results-setup.json")


def main():
    parser = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    parser.add_argument("--stand", required=True)
    parser.add_argument("--talosconfig", required=True)
    parser.add_argument("--kubeconfig", required=True)
    parser.add_argument("--creds", required=True)
    parser.add_argument("--out", required=True)
    Footholds(parser.parse_args()).all()
    print("footholds ready")


if __name__ == "__main__":
    main()
