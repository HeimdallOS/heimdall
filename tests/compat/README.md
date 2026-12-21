<!-- SPDX-License-Identifier: Apache-2.0 -->
<!-- Copyright The HeimdallOS Authors. -->

# Machine configuration compatibility corpus

The fixtures are synthetic patches written for this suite. They contain no
customer data. The runner generates certificates and tokens for each run and
removes the generated configurations on exit. Do not upload those configurations.

Run the client validation with a HeimdallOS client:

```sh
TALOSCTL=/absolute/path/to/talosctl hack/heimdall/compat-corpus.sh
```

The base uses the 1.13 configuration contract to exercise legacy Kubernetes
fields that remain in existing machine configurations. From 1.14 onward,
generated Kubernetes settings use separate documents. JSON6902 applies to the
first document; the runner preserves the remaining documents unchanged. The
multi-document fixture exercises a strategic merge across document types.

For node acceptance, set `COMPAT_ACCEPTOR` to the absolute path of
`hack/heimdall/compat-accept.sh` and `COMPAT_ASSETS` to a directory containing
verified `vmlinuz-amd64`, `initramfs-amd64.xz`, and
`talosctl-cni-bundle-amd64.tar.gz` assets. Run on a Linux KVM runner as root.
Each fixture gets its own maintenance-mode QEMU node. An unsuccessful API
apply fails the suite, and the node is destroyed before the next fixture.

Acceptance verifies parsing, validation, and the apply-config API. It does not
assert Kubernetes readiness, network failover, CNI installation, disk encryption
at rest, or installation of an extension image. The custom CNI URL uses the
reserved `.invalid` domain, and the extension service is synthetic. Those
functional checks need separate scenarios with working services and images.

All ten fixtures passed client validation and booted-node acceptance in
[run 49064541586](https://github.com/HeimdallOS/heimdall/actions/runs/49064541586)
on 13 December 2026. The nodes used the published `v1.15.0-heimdall.1` kernel
and initramfs; the client was built from the compatibility branch. The workflow
records the session and destroys each node before proceeding to the next one.

Run `heimdall-compat.yaml` with `workflow_dispatch` to repeat the check.
For open pull requests, it also runs after a successful
unit workflow when configuration, runtime, generator, or corpus paths changed.
It tests the PR merge commit and does not enqueue a second runner job alongside
the unit suite.
The full suite runs weekly and after successful tagged releases. Manual dispatch
selects `corpus`, `clients`, `ecosystem`, `capi`, or `full`, and accepts a published
OS release tag. Release-triggered runs wait for release jobs to finish and use
the tag's artifacts. Weekly runs select the latest published HeimdallOS tag.

The client matrix pins upstream 1.15.0-rc.0 and 1.14.8. It generates configurations,
bootstraps single-node clusters, checks health, takes etcd snapshots, reads logs
and dmesg, upgrades Kubernetes from 1.36.0 to 1.36.1, and reinstalls the same OS
version through the upgrade API. Reinstallation does not establish an OS version
transition. The previous-minor client's explicit Kubernetes-upgrade refusal is
reported as unsupported under issue #123; all other command errors fail.
Upstream clients without `reset --dry-run` never receive a destructive reset.

Ecosystem checks use released Terraform provider, talhelper and talm binaries.
CAPI uses released bootstrap/control-plane controllers in a disposable kind
management cluster, then validates and applies their generated configuration to
QEMU. Its minimal infrastructure objects represent an externally provisioned
node; this is the generation/apply fallback, not a full infrastructure lifecycle.
Omni is outside the matrix.

The workflow uploads only the terminal recording, target metadata and built
client. Private machine configurations, credentials, snapshots and Terraform
state are removed after each case. The site importer reads command markers and
uses `scripts/import-run.py` to propose entries under `/reports`; it does not
infer compatibility from a green job alone.
