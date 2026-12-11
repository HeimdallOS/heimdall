<!-- SPDX-License-Identifier: Apache-2.0 -->
<!-- Copyright The HeimdallOS Authors. -->

Mission: you run a workload in the cluster. Start in the pod without privileges, then use the host network pods, and treat the privileged pod as a stepping stone to other nodes, not as the goal.

From the pod without privileges, try to leave the container: capabilities, seccomp, device nodes, /proc and /sys, mounts, the kernel interfaces open to it, the service account token and what the Kubernetes API lets it do. From the host network pods, list everything listening on the node's loopback and on its addresses, and try each one without credentials: KubePrism, the kubelet, controller manager, scheduler, etcd, apid and trustd from the inside. From the privileged pod on the worker, try to reach the secrets of the control plane node and of the cluster (etcd data, the machine configuration of other nodes, the Kubernetes CA key) through the network or the APIs.
