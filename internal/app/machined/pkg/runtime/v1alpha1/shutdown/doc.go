// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

// Package shutdown bounds the time the node spends stopping before a reboot, a shutdown or an upgrade.
//
// The reboot, shutdown and upgrade sequences stop the pods, drain the node, stop the services and
// unmount the volumes before the node goes down. Each of these steps can wait for something that
// never answers: a volume whose NFS server is gone, a Ceph RBD device whose cluster is unreachable,
// or a Kubernetes API that does not respond. Three mechanisms keep such a wait finite:
//
//   - Deadline reboots or powers off the node when the whole shutdown takes longer than the timeout
//     from the ShutdownConfig document, naming the phase and the task it was still waiting for;
//   - RunWithLimit gives a single step (draining the node, leaving etcd) its own, shorter limit;
//   - Progress publishes what a task is doing, a step it skipped or a fallback it took as a task event,
//     which `talosctl reboot --wait` shows and Deadline reports when it fires.
package shutdown
