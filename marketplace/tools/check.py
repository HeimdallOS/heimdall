#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
# Copyright The HeimdallOS Authors.
"""Checks of the HeimdallOS catalog that `cozypkg validate` does not make.

Each check comes with the mistakes it has to notice: a copy of the catalog is
broken in one place, and the check must fail on it. Needs helm and PyYAML.
"""
import json
import pathlib
import re
import shutil
import subprocess
import sys
import tempfile

import yaml

HERE = pathlib.Path(__file__).resolve().parent
MARKETPLACE = HERE.parent
PACKAGES = "repos/heimdallos/packages"
APP = f"{PACKAGES}/apps/heimdallos"
RD = f"{PACKAGES}/system/heimdallos-rd"
SOURCE = f"{PACKAGES}/sources/heimdallos.yaml"
ENTRY = f"{RD}/cozyrds/heimdallos.yaml"
INDEX = "index/heimdallos.yaml"
INDEX_FIELDS = {"name", "ociRef", "version", "description", "homepage", "maintainer", "tags", "signing"}


class Wrong(Exception):
    """What a check found."""


def need(condition: object, message: str) -> None:
    if not condition:
        raise Wrong(message)


def load(path: pathlib.Path):
    return yaml.safe_load(path.read_text(encoding="utf-8"))


def render(root: pathlib.Path, *args: str, name: str = "demo") -> list[dict]:
    """The objects of the application; Wrong when helm refuses."""
    done = subprocess.run(
        ["helm", "template", name, str(root / APP), "--namespace", "tenant-demo", *args],
        capture_output=True, text=True, check=False)
    need(done.returncode == 0, done.stderr.strip())
    return [d for d in yaml.safe_load_all(done.stdout) if d]


def refused(root: pathlib.Path, *args: str, name: str = "demo") -> bool:
    try:
        render(root, *args, name=name)
    except Wrong:
        return True
    return False


def provisioner_arguments(objects: list[dict]) -> dict[str, str]:
    deployment = next(o for o in objects if o["kind"] == "Deployment")
    arguments = deployment["spec"]["template"]["spec"]["containers"][0]["args"]
    return dict(a.removeprefix("--").split("=", 1) for a in arguments)


def components(root):
    """The PackageSource names every chart, and the catalog entry refers to the application's artifact."""
    source = load(root / SOURCE)
    variant, = source["spec"]["variants"]
    listed = {c["path"]: c for c in variant["components"]}
    there = {str(p.parent.relative_to(root / PACKAGES)) for p in (root / PACKAGES).glob("*/*/Chart.yaml")}
    need(set(listed) == there, f"PackageSource and charts differ: {sorted(set(listed) ^ there)}")
    for path, component in listed.items():
        need(("install" in component) == path.endswith("-rd"), f"{path}: only the catalog entry is installed")
    artifact = f"{source['metadata']['name']}-{variant['name']}-{listed['apps/heimdallos']['name']}".replace(".", "-")
    referred = load(root / ENTRY)["spec"]["release"]["chartRef"]["name"]
    need(referred == artifact, f"the entry refers to {referred}, the artifact is {artifact}")


def entry(root):
    """The catalog entry is generated from the chart, and shows objects that exist."""
    done = subprocess.run([sys.executable, str(HERE / "gen-appdefs.py"), "--check", str(root / RD)],
                          capture_output=True, text=True, check=False)
    need(done.returncode == 0, done.stderr.strip())
    spec = load(root / ENTRY)["spec"]
    objects = render(root, "--set", "external=true", name=spec["release"]["prefix"] + "demo")
    there = {(o["kind"], o["metadata"]["name"]) for o in objects}
    # The provisioner makes the Secrets, and its Role names them.
    role = next(o for o in objects if o["kind"] == "Role" and o["metadata"]["name"].endswith("-provisioner"))
    there |= {("Secret", n) for rule in role["rules"] if "secrets" in rule["resources"] for n in rule.get("resourceNames", [])}
    for field, kind in (("secrets", "Secret"), ("services", "Service")):
        for selector in spec[field]["include"]:
            for wanted in selector["resourceNames"]:
                wanted = wanted.replace("{{ .name }}", "demo")
                need((kind, wanted) in there, f"the entry shows {kind} {wanted}, which nothing makes")


def schema(root):
    """values.yaml and its schema describe the same values, and the root stays open."""
    described = json.loads((root / APP / "values.schema.json").read_text(encoding="utf-8"))
    need("additionalProperties" not in described, "Cozystack adds keys at the root, which must stay open")
    values = load(root / APP / "values.yaml")
    need({k: v["default"] for k, v in described["properties"].items()} == values, "values.yaml and the defaults of its schema differ")
    text = (root / APP / "values.yaml").read_text(encoding="utf-8")
    documented = dict(re.findall(r"## @param \{[^}]*\} \[?(\w+)[^ ]* - (.*)", text))
    need(documented == {k: v["description"] for k, v in described["properties"].items()}, "values.yaml and its schema explain the values differently")
    render(root, "--set-json", '_cluster={"a":1}', "--set-json", '_namespace={"b":2}')


def limits(root):
    """Orders that can't work are refused before a machine starts."""
    for bad in ("controlPlanes=2", "workers=-1", "cores=1", "memory=2Gi", "memory=4G", "diskSize=5Gi", "memoryRequest=5Gi", "host=a b",
                "controlPlanes=3,storageClass=replicated", "podSubnet=10.42.0.0", "podSubnet=10.43.0.0/16"):
        need(refused(root, "--set", bad), f"the chart accepted {bad}")
    need(refused(root, name="x" * 51), "the chart accepted a name its machines can't have")


def machines(root):
    """The chart and the provisioner mean the same machines, disks and installer."""
    objects = render(root, "--set", "controlPlanes=3,workers=2")
    names = [o["metadata"]["name"] for o in objects if o["kind"] == "VirtualMachine"]
    need(names == ["demo-0", "demo-1", "demo-2", "demo-worker-0", "demo-worker-1"], f"the machines are {names}")
    for vm in (o for o in objects if o["kind"] == "VirtualMachine"):
        name, spec = vm["metadata"]["name"], vm["spec"]["template"]["spec"]
        need(vm["spec"]["template"]["metadata"]["labels"].get("catalog.heimdallos.dev/machine") == name, f"{name}: the provisioner looks for the label")
        first = next(d for d in spec["domain"]["devices"]["disks"] if d.get("disk", {}).get("bus") == "virtio")
        need(first["name"] == "system" and first["bootOrder"] == 1, f"{name}: /dev/vda is {first['name']}, and the machine installs itself there")
        volumes = {v["name"]: v for v in spec["volumes"]}
        need(volumes["config"]["cloudInitNoCloud"]["secretRef"]["name"] == f"{name}-config", f"{name}: the provisioner writes {name}-config")
    arguments = provisioner_arguments(objects)
    need((arguments["control-planes"], arguments["workers"]) == ("3", "2"), f"the provisioner gets {arguments}")
    release = load(root / APP / "Chart.yaml")["appVersion"]
    need(arguments["installer-image"] == f"ghcr.io/heimdallos/installer:v{release}", f"the machines install {arguments['installer-image']}")


def secrets(root):
    """No key is in the chart's objects, and the provisioner reaches only what belongs to its order."""
    objects = render(root, "--set", "controlPlanes=3,workers=1")
    need(not any(o["kind"] == "Secret" for o in objects), "the chart makes a Secret; the provisioner should")
    for role in (o for o in objects if o["kind"] == "Role"):
        for rule in role["rules"]:
            # A name can't limit create, and pods are found by their label.
            free = (rule["resources"], rule["verbs"]) in ((["secrets"], ["create"]), (["pods"], ["list"]))
            need(rule.get("resourceNames") or free, f"{role['metadata']['name']} may {rule['verbs']} any of {rule['resources']}")
    need(not any(o["kind"].startswith("Cluster") for o in objects), "the application asks for rights in the whole cluster")


def versions(root):
    """The charts, the images and the index entry have one version, and one file names the HeimdallOS release."""
    index = load(root / INDEX)
    need(set(index) == INDEX_FIELDS, f"the index entry has the fields {sorted(index)}")
    version = index["version"]
    need(re.fullmatch(r"v\d+\.\d+\.\d+", version), f"the version is {version}")
    values = load(root / APP / "values.yaml")
    for key, image in (("image", "node"), ("provisionerImage", "provisioner")):
        need(values[key] == f"ghcr.io/heimdallos/catalog/{image}:{version}", f"{key} is {values[key]}, the entry is {version}")
    for chart in (root / PACKAGES).glob("*/*/Chart.yaml"):
        need(load(chart)["version"] == version[1:], f"{chart.parent.name} has another version than {version}")
    release = load(root / APP / "Chart.yaml")["appVersion"]
    naming = [str(p.relative_to(root)) for p in root.rglob("*") if p.is_file() and release in p.read_text(encoding="utf-8")]
    need(naming == [f"{APP}/Chart.yaml"], f"{release} is named in {naming}")


def replace(path: str, old: str, new: str):
    """A mistake: one piece of a file is changed."""
    def mutate(root: pathlib.Path) -> None:
        file = root / path
        text = file.read_text(encoding="utf-8")
        if old not in text:
            sys.exit(f"the mistake can't be made: {path} has no {old!r}")
        file.write_text(text.replace(old, new, 1), encoding="utf-8")
    return mutate


CHECKS = {
    components: [
        replace(SOURCE, "path: apps/heimdallos", "path: apps/heimdall"),
        replace(SOURCE, "name: heimdallos.apps", "name: heimdallos.app"),
        replace(SOURCE, "        - name: heimdallos\n", "        - name: cluster\n"),
    ],
    entry: [
        replace(ENTRY, "kind: HeimdallOS", "kind: Heimdall"),
        replace(f"{APP}/values.schema.json", '"maximum": 64', '"maximum": 40'),
        replace(f"{APP}/templates/provisioner.yaml", "-admin-kubeconfig", "-kubeconfig"),
        replace(f"{APP}/templates/services.yaml", "{{ .Release.Name }}-external", "{{ .Release.Name }}-public"),
    ],
    schema: [
        replace(f"{APP}/values.schema.json", '"type": "object",', '"type": "object", "additionalProperties": false,'),
        replace(f"{APP}/values.yaml", "diskSize: 20Gi", "diskSize: 30Gi"),
        replace(f"{APP}/values.yaml", "vCPUs of each machine", "Cores of each machine"),
    ],
    limits: [
        replace(f"{APP}/templates/_helpers.tpl", "3072", "1024"),
        replace(f"{APP}/templates/_helpers.tpl", "(gt (int $v.controlPlanes) 1)", "(gt (int $v.controlPlanes) 9)"),
        replace(f"{APP}/templates/_helpers.tpl", "(len .Release.Name) 50", "(len .Release.Name) 60"),
        replace(f"{APP}/templates/_helpers.tpl", "eq $v.podSubnet $v.serviceSubnet", "eq $v.podSubnet $v.host"),
    ],
    machines: [
        replace(f"{APP}/templates/_machine.tpl", "catalog.heimdallos.dev/machine: {{ .name }}", "catalog.heimdallos.dev/node: {{ .name }}"),
        replace(f"{APP}/templates/_machine.tpl", "- { name: system, bootOrder: 1,", "- { name: extra, disk: { bus: virtio } }\n            - { name: system, bootOrder: 1,"),
        replace(f"{APP}/templates/_machine.tpl", "{{ .name }}-config }", "{{ .name }}-userdata }"),
        replace(f"{APP}/templates/_helpers.tpl", 'installer:v%s', 'installer:%s'),
    ],
    secrets: [
        replace(f"{APP}/templates/provisioner.yaml", "resources: [deployments], resourceNames: [{{ $name }}]", "resources: [deployments]"),
        replace(f"{APP}/templates/provisioner.yaml", "resources: [pods], verbs: [list]", "resources: [pods], verbs: [list, delete]"),
    ],
    versions: [
        replace(INDEX, "homepage:", "home:"),
        replace(INDEX, "version: v", "version: v1"),
        replace(f"{APP}/values.yaml", "catalog/node:v0.", "catalog/node:v9."),
        replace(f"{RD}/Chart.yaml", "version: 0.", "version: 9."),
        lambda root: (root / "release.txt").write_text(load(root / APP / "Chart.yaml")["appVersion"], encoding="utf-8"),
    ],
}


def noticed(check, mutate) -> str:
    """What the check says about a broken copy; empty when it says nothing."""
    with tempfile.TemporaryDirectory() as tmp:
        root = pathlib.Path(tmp) / "marketplace"
        shutil.copytree(MARKETPLACE, root, ignore=shutil.ignore_patterns("__pycache__"))
        mutate(root)
        try:
            check(root)
        except Wrong as e:
            return str(e)
    return ""


def main() -> None:
    failed = 0
    for check, mistakes in CHECKS.items():
        try:
            check(MARKETPLACE)
            print(f"ok    {check.__doc__}")
        except Wrong as e:
            failed += 1
            print(f"FAIL  {check.__doc__}\n      {e}")
            continue
        for i, mutate in enumerate(mistakes, 1):
            message = noticed(check, mutate)
            failed += not message
            print(f"      mistake {i}: " + (message.splitlines()[0][:150] if message else "NOT NOTICED"))
    if failed:
        sys.exit(f"{failed} problems")


if __name__ == "__main__":
    main()
