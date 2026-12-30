<!--
SPDX-License-Identifier: Apache-2.0
Copyright The HeimdallOS Authors.
-->
# HeimdallOS

A Kubernetes cluster whose nodes are virtual machines that run HeimdallOS. One control plane machine is enough for development; three keep the cluster and its data when one of them is lost.

The kubeconfig is in the Secret `<release>-admin-kubeconfig`, and the client configuration of the node API in `<release>-node-api`. The guide shows how to use them, what survives when a machine is replaced, and what to do when something does not start: <https://heimdallos.github.io/docs/how-to/cozystack/>.

The values are described in `values.yaml`.
