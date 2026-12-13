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

The initial validation used `v1.15.0-dev.8` in the Rivendell `dev2` pod.
Booted-node acceptance has not yet been verified.
