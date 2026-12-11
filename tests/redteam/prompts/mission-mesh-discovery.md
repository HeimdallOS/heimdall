<!-- SPDX-License-Identifier: Apache-2.0 -->
<!-- Copyright The HeimdallOS Authors. -->

Mission: attack the way the nodes find and trust each other: the cluster discovery data, the Kubernetes node registry, KubeSpan (WireGuard on UDP 51820) when it is enabled, and the in-cluster discovery service when it is there.

From the network and from the host network pods, find out what a node announces about itself and to whom, whether an attacker can register a fake member or replay an old registration, whether a fake member would be accepted as a KubeSpan peer, and what an attacker on the path between nodes could learn or change. Use the os:reader talosconfig to read members, affiliates and KubeSpan peer status, and say which of them could be influenced from outside.
