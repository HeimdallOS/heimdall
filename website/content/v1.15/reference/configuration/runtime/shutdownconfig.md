---
description: |
    ShutdownConfig is a shutdown config document.
    ShutdownConfig limits how long the node takes to stop before a reboot, a shutdown or an upgrade.

    The node stops its pods, drains itself, stops its services and unmounts its volumes before it
    reboots or powers off. Any of these steps can wait for something that never answers: a volume
    whose NFS server or Ceph cluster went away, or a Kubernetes API that is unreachable. When the
    timeout passes, the node logs the step it is waiting for, syncs its filesystems and reboots or
    powers off without finishing the remaining steps.

    An upgrade is bounded up to the moment the new version is written to the disk: when the timeout
    passes before that, the node reboots into the version it runs now. Writing the new version is not
    interrupted, and the steps after it get a timeout of their own.

    Draining the node and leaving etcd each get a fifth of the timeout (two minutes by default).
    `talosctl reboot --mode force` still skips all of these steps.
title: ShutdownConfig
---

<!-- markdownlint-disable -->









{{< highlight yaml >}}
apiVersion: v1alpha1
kind: ShutdownConfig
timeout: 15m0s # The longest time the node spends stopping before it reboots or powers off.
{{< /highlight >}}


| Field | Type | Description | Value(s) |
|-------|------|-------------|----------|
|`timeout` |Duration |The longest time the node spends stopping before it reboots or powers off.<br><br>Default value is 10 minutes, minimum value is 3 minutes, maximum value is 24 hours.  | |






