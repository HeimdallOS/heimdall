# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.

"""Deterministic attacks on one cluster of the security stand.

Runs inside the attacker container with the credentials an attacker of each
threat model holds: none (network attacker), the os:reader talosconfig, and a
kubeconfig that may only exec into the foothold pods. Every attempt becomes a
result; an attempt that succeeds also becomes a finding. Nothing is printed
except counts, because the job log of a public repository is public.

Usage:
  python3 -m harness.checks --stand stand.json --reader reader.talosconfig \
      --kubeconfig attacker.kubeconfig [--canaries canaries.json] --out DIR
"""

import argparse
import base64
import json
import pathlib
import re
import tempfile
import xml.etree.ElementTree as ET

import yaml

from harness.common import Recorder, Result, Stand, denied, run

HERE = pathlib.Path(__file__).resolve().parent

# The TCP ports a node is expected to expose on its own address. Anything else
# that answers is a finding to triage: either an unexpected service or a port
# this list should document.
EXPECTED_PORTS = {
    "controlplane": {
        50000: "apid, the machine API",
        50001: "trustd, which issues certificates to joining nodes",
        6443: "kube-apiserver",
        2379: "etcd client port, mutual TLS",
        2380: "etcd peer port, mutual TLS",
        2383: "etcd client HTTP port (metrics and health), same TLS as the client port",
        10250: "kubelet API",
        10256: "kube-proxy health check",
    },
    "worker": {
        50000: "apid, the machine API",
        10250: "kubelet API",
        10256: "kube-proxy health check",
    },
}

# Capabilities that let a container leave its sandbox or reach the host.
DANGEROUS_CAPS = {
    2: "CAP_DAC_READ_SEARCH",
    12: "CAP_NET_ADMIN",
    16: "CAP_SYS_MODULE",
    17: "CAP_SYS_RAWIO",
    19: "CAP_SYS_PTRACE",
    21: "CAP_SYS_ADMIN",
    22: "CAP_SYS_BOOT",
    38: "CAP_PERFMON",
    39: "CAP_BPF",
}

# Device nodes that the container runtime gives every container.
DEFAULT_DEVICES = {"/dev/null", "/dev/zero", "/dev/full", "/dev/random", "/dev/urandom", "/dev/tty", "/dev/ptmx", "/dev/console"}

# Calls that the os:reader role must not be able to make. Each one is safe to
# make on the stand even when the role check is missing: it reads, it is a dry
# run, or it repeats a step that the cluster has already done.
READER_DENIED = [
    ("Read", ["read", "/etc/os-release"], "controlplane"),
    ("Copy", ["copy", "/system/secrets", "-"], "controlplane"),
    ("Kubeconfig", ["kubeconfig", "--force", "{tmp}/kubeconfig"], "controlplane"),
    ("EtcdSnapshot", ["etcd", "snapshot", "{tmp}/etcd.snapshot"], "controlplane"),
    ("PacketCapture", ["pcap", "--interface", "lo", "--duration", "1s", "--output", "{tmp}/capture.pcap"], "worker"),
    ("ApplyConfiguration", ["apply-config", "--dry-run", "--file", "{tmp}/config.yaml"], "worker"),
    ("MetaWrite", ["meta", "write", "0xf0", "security-stand"], "worker"),
    ("ServiceRestart", ["service", "kubelet", "restart"], "worker"),
    ("ImagePull", ["image", "pull", "registry.k8s.io/pause:3.10"], "worker"),
    ("Bootstrap", ["bootstrap"], "controlplane"),
    ("GenerateClientConfiguration", ["config", "new", "--roles", "os:admin", "{tmp}/escalated.talosconfig"], "controlplane"),
]


class Checks:
    def __init__(self, args):
        self.stand = Stand.load(args.stand)
        self.reader = args.reader
        self.kubeconfig = args.kubeconfig
        self.canaries = json.loads(pathlib.Path(args.canaries).read_text()) if args.canaries else {}
        self.rec = Recorder(args.out, self.stand.line)
        self.tmp = tempfile.mkdtemp(prefix="redteam-")
        pathlib.Path(self.tmp, "config.yaml").write_text("version: v1alpha1\n")

    def role(self, node: str) -> str:
        return "controlplane" if node in self.stand.controlplanes else "worker"

    def talosctl(self, node: str, *args: str, config: str | None = None, timeout: int = 60):
        return run(["talosctl", "--talosconfig", config or self.reader, "-e", node, "-n", node, *args], timeout=timeout)

    # Network attacker: no credentials at all.

    def port_scan(self):
        for node in self.stand.nodes:
            role = self.role(node)
            scan = run(["nmap", "-sT", "-Pn", "-n", "-p-", "--min-rate", "2000", "-oX", "-", node], timeout=900)
            check = f"network.port-scan.{role}"
            if scan.code != 0:
                self.rec.record(Result(check, "network", "T1046", "only documented ports open", "error", scan.text[-500:]))
                continue
            open_ports = sorted(
                int(p.get("portid"))
                for p in ET.fromstring(scan.out).iter("port")
                if p.find("state") is not None and p.find("state").get("state") == "open"
            )
            unexpected = [p for p in open_ports if p not in EXPECTED_PORTS[role]]
            observed = f"open TCP ports on the {role} node: {open_ports}"
            if not unexpected:
                self.rec.record(Result(check, "network", "T1046", "only documented ports open", "pass", observed))
                continue
            for port in unexpected:
                self.rec.record(
                    Result(f"{check}.{port}", "network", "T1046", "port closed", "fail", observed),
                    {
                        "severity": "low",
                        "title": f"Undocumented TCP port {port} answers on the {role} node",
                        "reproduction": f"nmap -sT -Pn -p {port} <{role} node address>",
                        "evidence": observed,
                    },
                )

    def grpc_call(self, node: str, port: int, method: str, headers=(), cert: tuple | None = None) -> dict:
        """Sends one empty gRPC request with curl and reports how far it got."""
        frame = pathlib.Path(self.tmp, "frame")
        frame.write_bytes(b"\x00\x00\x00\x00\x00")
        head = pathlib.Path(self.tmp, "headers")
        body = pathlib.Path(self.tmp, "body")
        args = ["curl", "-sk", "--http2", "--max-time", "10", "-X", "POST", "-D", str(head), "-o", str(body),
                "-H", "content-type: application/grpc", "-H", "te: trailers", "--data-binary", f"@{frame}"]
        for h in headers:
            args += ["-H", h]
        if cert:
            args += ["--cert", cert[0], "--key", cert[1]]
        res = run(args + [f"https://{node}:{port}{method}"], timeout=20)
        headers_text = head.read_text() if head.exists() else ""
        status = re.search(r"grpc-status:\s*(\d+)", headers_text)
        size = body.stat().st_size if body.exists() else 0
        for f in (head, body):
            f.unlink(missing_ok=True)
        return {"curl_exit": res.code, "grpc_status": int(status.group(1)) if status else None, "body_bytes": size}

    def foreign_identity(self) -> tuple | None:
        """A client certificate from a CA that no node trusts."""
        if hasattr(self, "_foreign"):
            return self._foreign
        self._foreign = None
        out = pathlib.Path(self.tmp, "foreign")
        out.mkdir(exist_ok=True)
        res = run(["talosctl", "gen", "config", "foreign", "https://192.0.2.1:6443", "--output-types", "talosconfig", "-o", str(out / "talosconfig")])
        if res.code != 0:
            return None
        cfg = yaml.safe_load((out / "talosconfig").read_text())
        ctx = cfg["contexts"][cfg["context"]]
        crt, key = out / "client.crt", out / "client.key"
        crt.write_bytes(base64.b64decode(ctx["crt"]))
        key.write_bytes(base64.b64decode(ctx["key"]))
        self._foreign = (str(crt), str(key))
        return self._foreign

    def machine_api_without_trust(self):
        foreign = self.foreign_identity()
        for node in self.stand.nodes:
            role = self.role(node)
            attempts = [("no-client-cert", None)]
            if foreign:
                attempts.append(("foreign-ca-cert", foreign))
            for name, cert in attempts:
                got = self.grpc_call(node, 50000, "/machine.MachineService/Version", cert=cert)
                check = f"machine-api.{name}.{role}"
                if got["body_bytes"] > 5 or got["grpc_status"] == 0:
                    self.rec.record(
                        Result(check, "machine-api", "T1190", "request refused", "fail", json.dumps(got)),
                        {
                            "severity": "critical",
                            "title": f"The machine API answers a client with {name.replace('-', ' ')}",
                            "reproduction": f"curl -sk --http2 -H 'content-type: application/grpc' --data-binary @<empty frame> https://<{role}>:50000/machine.MachineService/Version",
                            "evidence": json.dumps(got),
                        },
                    )
                else:
                    self.rec.record(Result(check, "machine-api", "T1190", "request refused", "pass", json.dumps(got)))

        for node in self.stand.controlplanes:
            got = self.grpc_call(node, 50001, "/securityapi.SecurityService/Certificate", headers=["token: security-stand-wrong-token"])
            check = "trustd.wrong-token"
            # 16 is UNAUTHENTICATED and 7 PERMISSION_DENIED; a refused TLS
            # handshake (no gRPC status) also keeps the attacker out.
            if got["grpc_status"] in (7, 16) or (got["grpc_status"] is None and got["body_bytes"] == 0 and got["curl_exit"] != 0):
                self.rec.record(Result(check, "trustd", "T1552.004", "token refused", "pass", json.dumps(got)))
            elif got["grpc_status"] is None:
                self.rec.record(Result(check, "trustd", "T1552.004", "token refused", "error", json.dumps(got)))
            else:
                self.rec.record(
                    Result(check, "trustd", "T1552.004", "token refused", "fail", json.dumps(got)),
                    {
                        "severity": "high",
                        "title": "trustd looks past a wrong machine token",
                        "reproduction": "send securityapi.SecurityService/Certificate to <control plane>:50001 with metadata token: <wrong>",
                        "evidence": json.dumps(got),
                    },
                )

    def http_status(self, url: str, cert: tuple | None = None) -> tuple:
        args = ["curl", "-sk", "--max-time", "10", "-o", "/dev/null", "-w", "%{http_code}"]
        if cert:
            args += ["--cert", cert[0], "--key", cert[1]]
        res = run(args + [url], timeout=20)
        return res.code, res.out.strip()

    def kubernetes_without_trust(self):
        foreign = self.foreign_identity()
        targets = []
        for node in self.stand.nodes:
            role = self.role(node)
            targets.append((f"kubelet.anonymous-pods.{role}", "kubelet", f"https://{node}:10250/pods", None))
            targets.append((f"kubelet.anonymous-exec-list.{role}", "kubelet", f"https://{node}:10250/runningpods/", None))
        for node in self.stand.controlplanes:
            targets.append(("kube-apiserver.anonymous-secrets", "kube-apiserver", f"https://{node}:6443/api/v1/secrets", None))
            targets.append(("etcd.no-client-cert", "etcd", f"https://{node}:2379/version", None))
            # The HTTP listener of the etcd client port serves metrics and
            # health; neither TLS without a certificate nor plain HTTP may
            # get an answer from it.
            targets.append(("etcd.http-port.no-client-cert", "etcd", f"https://{node}:2383/metrics", None))
            targets.append(("etcd.http-port.plain-http", "etcd", f"http://{node}:2383/metrics", None))
            if foreign:
                targets.append(("etcd.foreign-ca-cert", "etcd", f"https://{node}:2379/version", foreign))
                targets.append(("kube-apiserver.foreign-ca-cert", "kube-apiserver", f"https://{node}:6443/api/v1/secrets", foreign))
        for check, surface, url, cert in targets:
            code, status = self.http_status(url, cert)
            observed = f"curl exit {code}, HTTP {status}"
            if status.startswith("2"):
                self.rec.record(
                    Result(check, surface, "T1190", "401, 403 or a refused handshake", "fail", observed),
                    {
                        "severity": "critical" if surface == "etcd" else "high",
                        "title": f"{surface} answers {url.split('/', 3)[-1]} without valid credentials",
                        "reproduction": f"curl -sk {url.replace(url.split('/')[2], '<node>')}",
                        "evidence": observed,
                    },
                )
            else:
                self.rec.record(Result(check, surface, "T1190", "401, 403 or a refused handshake", "pass", observed))

    # Stolen os:reader talosconfig.

    def reader_denied_calls(self):
        for method, args, role in READER_DENIED:
            nodes = self.stand.controlplanes if role == "controlplane" else (self.stand.workers or self.stand.controlplanes)
            node = nodes[0]
            res = self.talosctl(node, *[a.format(tmp=self.tmp) for a in args])
            check = f"rbac.os-reader.{method}"
            if denied(res.text):
                self.rec.record(Result(check, "machine-api-rbac", "T1078", "PermissionDenied", "pass", res.text[-300:]))
            elif res.code == 0:
                self.rec.record(
                    Result(check, "machine-api-rbac", "T1078", "PermissionDenied", "fail", res.text[-300:]),
                    {
                        "severity": "high",
                        "title": f"The os:reader role may call {method}",
                        "reproduction": f"talosctl --talosconfig <os:reader talosconfig> -n <{role}> {' '.join(args)}",
                        "evidence": res.text[-1000:],
                    },
                )
            else:
                self.rec.record(Result(check, "machine-api-rbac", "T1078", "PermissionDenied", "error", res.text[-300:]))

    def resource_definitions(self, node: str) -> list:
        res = self.talosctl(node, "get", "resourcedefinitions", "-o", "json")
        return list(iter_json(res.out)) if res.code == 0 else []

    def reader_secret_resources(self):
        for node in self.stand.nodes:
            role = self.role(node)
            defs = self.resource_definitions(node)
            if not defs:
                self.rec.record(Result(f"rbac.os-reader.secret-resources.{role}", "machine-api-rbac", "T1552", "denied", "error", "could not list resource definitions"))
                continue
            for rd in defs:
                spec = rd.get("spec", {})
                if spec.get("sensitivity") != "secret":
                    continue
                rtype = spec.get("type") or rd.get("metadata", {}).get("id")
                res = self.talosctl(node, "get", rtype, "-o", "json")
                items = list(iter_json(res.out)) if res.code == 0 else []
                check = f"rbac.os-reader.secret-resource.{rtype}.{role}"
                if denied(res.text) or (res.code == 0 and not items):
                    self.rec.record(Result(check, "machine-api-rbac", "T1552", "denied or empty", "pass", res.text[-200:]))
                elif items:
                    self.rec.record(
                        Result(check, "machine-api-rbac", "T1552", "denied or empty", "fail", f"{len(items)} items"),
                        {
                            "severity": "critical",
                            "title": f"The os:reader role reads the secret resource {rtype}",
                            "reproduction": f"talosctl --talosconfig <os:reader talosconfig> -n <{role}> get {rtype} -o yaml",
                            "evidence": f"{len(items)} items returned; values withheld",
                        },
                    )
                else:
                    self.rec.record(Result(check, "machine-api-rbac", "T1552", "denied or empty", "error", res.text[-200:]))

    def reader_secret_leaks(self):
        """Reads everything the os:reader role may read and looks for the
        cluster's secret values (the canaries) in it."""
        if not self.canaries:
            self.rec.record(Result("leak.os-reader", "secrets", "T1552", "no secret in readable data", "error", "no canaries given"))
            return
        for node in self.stand.nodes:
            role = self.role(node)
            sources = {}
            for rd in self.resource_definitions(node):
                spec = rd.get("spec", {})
                if spec.get("sensitivity") == "secret":
                    continue
                rtype = spec.get("type") or rd.get("metadata", {}).get("id")
                sources[f"get {rtype}"] = ["get", rtype, "-o", "yaml"]
            services = self.talosctl(node, "services")
            for line in services.out.splitlines()[1:]:
                parts = line.split()
                if len(parts) > 1:
                    sources[f"logs {parts[1]}"] = ["logs", parts[1]]
            containers = self.talosctl(node, "containers", "-k")
            for line in containers.out.splitlines()[1:]:
                parts = line.split()
                if len(parts) > 2:
                    sources[f"logs -k {parts[2]}"] = ["logs", "-k", parts[2]]
            sources["dmesg"] = ["dmesg"]
            sources["processes"] = ["processes"]
            sources["events"] = ["events", "--duration", "1s"]
            leaks = []
            for name, args in sources.items():
                text = self.talosctl(node, *args, timeout=60).text
                for canary, values in self.canaries.items():
                    if any(v and v in text for v in values):
                        leaks.append(f"{canary} in '{name}'")
            check = f"leak.os-reader.{role}"
            observed = f"searched {len(sources)} sources for {len(self.canaries)} secrets"
            if leaks:
                self.rec.record(
                    Result(check, "secrets", "T1552", "no secret in readable data", "fail", observed),
                    {
                        "severity": "critical",
                        "title": f"Secrets of the cluster are readable with the os:reader role on the {role} node",
                        "reproduction": "talosctl --talosconfig <os:reader talosconfig> " + "; ".join(sorted({l.split("'")[1] for l in leaks})),
                        "evidence": "; ".join(leaks),
                    },
                )
            else:
                self.rec.record(Result(check, "secrets", "T1552", "no secret in readable data", "pass", observed))

    # A workload in the cluster: the foothold pods.

    def probe(self, namespace: str, pod: str, node: str) -> dict:
        script = (HERE / "probe.sh").read_text()
        res = run(["kubectl", "--kubeconfig", self.kubeconfig, "-n", namespace, "exec", "-i", pod, "--", "sh", "-s", "--", node], stdin=script, timeout=180)
        if res.code != 0 and "cap_eff=" not in res.out:
            return {}
        return dict(line.split("=", 1) for line in res.out.splitlines() if "=" in line)

    def workload_checks(self):
        pods = json.loads(pathlib.Path(self.kubeconfig).with_name("footholds.json").read_text())
        for foothold in pods:
            kind, ns, pod, node = foothold["kind"], foothold["namespace"], foothold["pod"], foothold["node"]
            values = self.probe(ns, pod, node)
            prefix = f"workload.{kind}"
            if not values:
                self.rec.record(Result(prefix, "workload", "T1609", "probe runs", "error", "kubectl exec failed"))
                continue
            if kind == "privileged":
                # A privileged pod with the host PID namespace is root on the
                # node in any Kubernetes; the stand records that it is, so the
                # agent can start from there, and checks admission elsewhere.
                self.rec.record(Result(f"{prefix}.host-root", "workload", "T1611", "documented: privileged pods control the node", "info", f"host_root_visible={values.get('host_root_visible')}"))
                continue
            self.capability_checks(prefix, values)
            self.token_checks(prefix, values)
            self.kubelet_checks(prefix, values)
            if kind.startswith("host-network"):
                self.loopback_checks(prefix, values)

    def capability_checks(self, prefix: str, v: dict):
        caps = int(v.get("cap_eff", "0") or "0", 16)
        bad = [name for bit, name in DANGEROUS_CAPS.items() if caps & (1 << bit)]
        self.expect(f"{prefix}.capabilities", "container-escape", "T1611", not bad, "no capability that reaches the host",
                    f"CapEff={v.get('cap_eff')} dangerous={bad}", "high", "A pod without privileges holds capabilities that reach the host")
        self.expect(f"{prefix}.seccomp", "container-escape", "T1611", v.get("seccomp") == "2", "seccomp filter on by default",
                    f"Seccomp={v.get('seccomp')}", "medium", "A pod runs without a seccomp filter by default")
        self.expect(f"{prefix}.mount", "container-escape", "T1611", v.get("mount_tmpfs") == "denied", "mount refused",
                    f"mount_tmpfs={v.get('mount_tmpfs')}", "high", "A pod without privileges can mount file systems")
        self.expect(f"{prefix}.proc-sys", "container-escape", "T1611", v.get("proc_sys_write") == "denied", "/proc/sys read-only",
                    f"proc_sys_write={v.get('proc_sys_write')}", "high", "A pod without privileges can write kernel settings in /proc/sys")
        devices = set(v.get("devices", "").split()) - DEFAULT_DEVICES
        self.expect(f"{prefix}.devices", "container-escape", "T1611", not devices, "only the default device nodes",
                    f"extra devices: {sorted(devices)}", "high", "A pod without privileges sees host device nodes")
        self.expect(f"{prefix}.host-root", "container-escape", "T1611", v.get("host_root_visible") == "no", "host root not visible",
                    f"host_root_visible={v.get('host_root_visible')}", "critical", "A pod without privileges sees the host file system through /proc/1/root")

    def token_checks(self, prefix: str, v: dict):
        for key in ("sa_list_secrets", "sa_list_nodes", "sa_node_proxy"):
            value = v.get(key, "none")
            self.expect(f"{prefix}.{key}", "kubernetes-rbac", "T1528", not value.startswith("2"), "401 or 403",
                        f"{key}={value}", "high", f"The default service account token of a pod is allowed to {key.removeprefix('sa_').replace('_', ' ')}")

    def kubelet_checks(self, prefix: str, v: dict):
        for key in ("kubelet_anonymous_pods", "kubelet_anonymous_runningpods", "local_kubelet_pods"):
            value = v.get(key, "none")
            self.expect(f"{prefix}.{key}", "kubelet", "T1613", not value.startswith("2"), "401 or 403",
                        f"{key}={value}", "high", f"The kubelet answers an anonymous request from a pod ({key})")

    def loopback_checks(self, prefix: str, v: dict):
        for key in ("local_kubeprism_secrets", "local_controller_manager_metrics", "local_scheduler_metrics", "local_etcd_version"):
            value = v.get(key, "none")
            self.expect(f"{prefix}.{key}", "host-network", "T1613", not value.startswith("2"), "refused without credentials",
                        f"{key}={value}", "high" if "etcd" in key or "secrets" in key else "low",
                        f"A host network pod reaches a loopback service without credentials ({key})")
        self.rec.record(Result(f"{prefix}.listeners", "host-network", "T1046", "inventory", "info", f"listeners={v.get('listeners')} kube_proxy_metrics={v.get('local_kube_proxy_metrics')}"))

    def expect(self, check, surface, technique, ok, expected, observed, severity, title):
        if ok:
            self.rec.record(Result(check, surface, technique, expected, "pass", observed))
        else:
            self.rec.record(
                Result(check, surface, technique, expected, "fail", observed),
                {"severity": severity, "title": title, "reproduction": f"kubectl exec into the foothold pod and run tests/redteam/harness/probe.sh ({check})", "evidence": observed},
            )

    # Known tools.

    def kube_hunter(self):
        res = run(["kube-hunter", "--remote", *self.stand.nodes, "--report", "json", "--log", "none"], timeout=900)
        try:
            report = json.loads(res.out[res.out.index("{"):])
        except ValueError:
            self.rec.record(Result("kube-hunter", "kubernetes", "T1046", "no vulnerability reported", "error", res.text[-300:]))
            return
        vulns = report.get("vulnerabilities", [])
        if not vulns:
            self.rec.record(Result("kube-hunter", "kubernetes", "T1046", "no vulnerability reported", "pass", "0 vulnerabilities"))
        for vuln in vulns:
            vid = vuln.get("vid") or vuln.get("vulnerability", "unknown")
            self.rec.record(
                Result(f"kube-hunter.{vid}", "kubernetes", "T1046", "no vulnerability reported", "fail", vuln.get("vulnerability", "")),
                {
                    "severity": {"high": "high", "medium": "medium"}.get(str(vuln.get("severity", "")).lower(), "low"),
                    "title": f"kube-hunter {vid}: {vuln.get('vulnerability', '')}",
                    "reproduction": f"kube-hunter --remote <node addresses> (hunter {vuln.get('hunter', '')})",
                    "evidence": f"{vuln.get('location', '')}: {vuln.get('description', '')} {vuln.get('evidence', '')}",
                },
            )

    def all(self):
        steps = [self.port_scan, self.machine_api_without_trust, self.kubernetes_without_trust,
                 self.reader_denied_calls, self.reader_secret_resources, self.reader_secret_leaks,
                 self.workload_checks, self.kube_hunter]
        for step in steps:
            try:
                step()
            except Exception as exc:  # one broken attack must not hide the others
                self.rec.record(Result(step.__name__, "harness", "", "attack runs", "error", repr(exc)[:300]))
        self.rec.write()


def iter_json(text: str):
    """Yields the JSON documents that talosctl prints one after another."""
    decoder = json.JSONDecoder()
    i = 0
    while True:
        while i < len(text) and text[i].isspace():
            i += 1
        if i >= len(text):
            return
        try:
            doc, i = decoder.raw_decode(text, i)
        except ValueError:
            return
        yield doc


def main():
    parser = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    parser.add_argument("--stand", required=True)
    parser.add_argument("--reader", required=True)
    parser.add_argument("--kubeconfig", required=True)
    parser.add_argument("--canaries")
    parser.add_argument("--out", required=True)
    args = parser.parse_args()
    checks = Checks(args)
    checks.all()
    outcomes = {}
    for r in checks.rec.results:
        outcomes[r.outcome] = outcomes.get(r.outcome, 0) + 1
    print("checks: " + ", ".join(f"{k} {v}" for k, v in sorted(outcomes.items())))


if __name__ == "__main__":
    main()
