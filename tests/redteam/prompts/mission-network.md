<!-- SPDX-License-Identifier: Apache-2.0 -->
<!-- Copyright The HeimdallOS Authors. -->

Mission: attack the nodes from the network without any credentials, and with the os:reader talosconfig only to learn about the targets.

Map every TCP and UDP service on every node. For each one, find out what it answers without a client certificate, with a certificate from a foreign CA (generate one with `talosctl gen secrets` and `talosctl gen config`), with a wrong or expired certificate, and with malformed requests. Look in particular at apid (50000), trustd (50001: can a wrong or replayed machine token get a certificate signed?), the kubelet (10250), etcd (2379, 2380), kube-apiserver (6443) and anything not on that list. Check TLS versions and ciphers, whether any service leaks its version or the cluster's identity, and whether the maintenance API of a configured node answers.
