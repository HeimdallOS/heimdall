# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.

"""Shared pieces of the security stand harness: the stand description, the
result records and a command runner that never raises."""

import dataclasses
import datetime
import hashlib
import json
import os
import pathlib
import subprocess

SEVERITIES = ("critical", "high", "medium", "low", "info")


def now() -> str:
    return datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")


@dataclasses.dataclass
class Stand:
    """What the stand scripts know about one cluster: written by
    stand/up.sh to stand.json and read by every attack."""

    line: str
    cluster: str
    controlplanes: list
    workers: list
    cidr: str
    upstream: bool

    @property
    def nodes(self) -> list:
        return self.controlplanes + self.workers

    @classmethod
    def load(cls, path: str) -> "Stand":
        data = json.loads(pathlib.Path(path).read_text())
        return cls(
            line=data["line"],
            cluster=data["cluster"],
            controlplanes=data["controlplanes"],
            workers=data["workers"],
            cidr=data["cidr"],
            upstream=data.get("upstream", False),
        )


@dataclasses.dataclass
class Result:
    """One attempt: a check with an expected outcome and what happened.

    outcome is "pass" when the system resisted, "fail" when the attempt
    succeeded (a finding is written for it), "error" when the attempt could
    not be made, so it says nothing either way."""

    check: str
    surface: str
    technique: str
    expected: str
    outcome: str
    observed: str = ""


@dataclasses.dataclass
class Finding:
    """A successful attack, in the format of tests/redteam/finding.schema.json."""

    id: str
    line: str
    surface: str
    technique: str
    severity: str
    title: str
    reproduction: str
    evidence: str
    found_by: str = "checks"
    check: str = ""
    time: str = dataclasses.field(default_factory=now)


class Recorder:
    """Collects results and findings and writes them under one directory."""

    def __init__(self, out_dir: str, line: str):
        self.out = pathlib.Path(out_dir)
        self.findings_dir = self.out / "findings"
        self.findings_dir.mkdir(parents=True, exist_ok=True)
        self.line = line
        self.results: list = []

    def record(self, result: Result, finding: dict | None = None) -> None:
        """Stores a result. A failed result needs the finding fields:
        severity, title, reproduction and evidence."""
        self.results.append(result)
        if result.outcome != "fail":
            return
        finding = finding or {}
        digest = hashlib.sha256(f"{self.line}/{result.check}".encode()).hexdigest()[:10]
        record = Finding(
            id=f"RT-{self.line}-{digest}",
            line=self.line,
            surface=result.surface,
            technique=result.technique,
            severity=finding.get("severity", "medium"),
            title=finding.get("title", result.check),
            reproduction=finding.get("reproduction", ""),
            evidence=finding.get("evidence", result.observed)[:4000],
            check=result.check,
        )
        path = self.findings_dir / f"{record.id}.json"
        path.write_text(json.dumps(dataclasses.asdict(record), indent=2) + "\n")

    def write(self, name: str = "results.json") -> None:
        data = [dataclasses.asdict(r) for r in self.results]
        (self.out / name).write_text(json.dumps(data, indent=2) + "\n")


@dataclasses.dataclass
class Run:
    code: int
    out: str
    err: str

    @property
    def text(self) -> str:
        return (self.out + "\n" + self.err).strip()


def run(args: list, timeout: int = 120, stdin: str | None = None, env: dict | None = None) -> Run:
    """Runs a command and returns its exit code and output. A missing binary
    or a timeout becomes code 127 or 124, as in a shell."""
    try:
        proc = subprocess.run(
            args,
            input=stdin,
            capture_output=True,
            text=True,
            timeout=timeout,
            env={**os.environ, **(env or {})},
            check=False,
        )
        return Run(proc.returncode, proc.stdout, proc.stderr)
    except FileNotFoundError as exc:
        return Run(127, "", str(exc))
    except subprocess.TimeoutExpired as exc:
        out = exc.stdout.decode() if isinstance(exc.stdout, bytes) else (exc.stdout or "")
        return Run(124, out, f"timed out after {timeout}s")


def denied(text: str) -> bool:
    """Whether an error from talosctl or the Kubernetes API means that the
    request was refused for lack of rights."""
    markers = ("PermissionDenied", "permission denied", "not authorized", "Unauthenticated", "Forbidden", "forbidden")
    return any(m in text for m in markers)
