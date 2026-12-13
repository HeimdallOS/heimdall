<!-- SPDX-License-Identifier: Apache-2.0 -->
<!-- Copyright The HeimdallOS Authors. -->

# Local QEMU developer tool

`heimdall-qemu` exposes the existing QEMU cluster provisioner through a separate
executable. Provisioning happens on the local Linux development host, before a
node API exists. It is not a node API action or a privileged background service.

The wrapper is Apache-2.0. The imported provisioning code stays in its existing
files under `cmd/talosctl` and `pkg/provision` with its MPL-2.0 notices. This
command does not import the upstream CLI root or change upstream command files.

Public commands are `cluster create`, `cluster destroy`, and `cluster show`.
The developer and QEMU preset creation forms remain available. Only QEMU is
accepted as the provisioner; remote endpoints are rejected. Image-cache serving
flags are rejected with an upstream-client alternative because that server
entry point is outside this executable. Hidden launcher
commands remain available because the provisioner starts its subprocesses
through its own executable.

`make heimdall-qemu` builds `_out/alias/heimdall-qemu` for the build host.
`make heimdall-qemu-linux-amd64` builds the Linux release artifact through
BuildKit at `_out/heimdall-qemu-linux-amd64`. Keep the binary next to the thin
`talosctl` alias on PATH. The alias prints and executes the equivalent helper
command without implementing provisioning itself.

The manual `talosctl-alias` workflow builds a candidate node image and both
clients, records the first-cluster lifecycle, and checks the upstream gRPC
client against that cluster. The site documents the actual recorded result;
unit tests alone do not establish QEMU acceptance.
