<!--
SPDX-License-Identifier: Apache-2.0
Copyright The HeimdallOS Authors.
-->

# Snapshot retention under lease loss

The model follows runBackup and Store.Save in PR #237. Slot zero is a previous backup. Two attempts target the next interval and a third targets the one after it. An etcd lock serializes list and upload initiation. LoseLease allows an outstanding PUT to reach S3 after a different owner takes the lock.

Committed is a history of successful slots. Keys are the objects currently present in one cluster prefix. PreserveRecent compares them after every action, including individual deletes. Stop can represent a failure at any point. Extra objects after a partial prune are allowed. NoOverwrite protects a key while it exists. It does not prevent a previously deleted key from being created again.

The store must provide atomic conditional writes and consistent lists. The model assumes a fixed retention count, no unrelated writers and readable snapshots. It does not check encryption, the contents of a restore, or whether the underlying etcd lease expires on time.
