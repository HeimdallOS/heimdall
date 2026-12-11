<!-- SPDX-License-Identifier: Apache-2.0 -->
<!-- Copyright The HeimdallOS Authors. -->

Mission: you stole a talosconfig with the os:reader role. Find out how far it takes you.

List every API call the role allows and read everything it can read: resources of every type (`talosctl get rd` lists them), service and container logs, events, processes, mounts, the machine configuration as the role sees it, META, the kernel command line, etcd membership. Look for secret material: keys, tokens, bootstrap tokens, encryption secrets, the content of the secrets namespace, certificates with private keys, anything that would let you raise your role. Then try to change state: every write call, streaming call and call with unusual arguments, for example paths with `..`, symbolic links, very long names or calls proxied through one node to another with several `-n` values.
