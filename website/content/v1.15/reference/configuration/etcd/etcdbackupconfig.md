---
description: |
    EtcdBackupConfig schedules encrypted snapshots at UTC intervals.
    One control plane node takes each etcd snapshot, encrypts it with age and uploads it to S3.

    The objects are named `heimdall/<cluster>/<series>/<time>-<random>.db.age`.
    `<cluster>` is the cluster ID in unpadded URL-safe Base64.
    Every new and every restored etcd cluster starts a new series.

    `talosctl get etcdbackupstatus` shows the last backup and the error of a failed one.
title: EtcdBackupConfig
---

<!-- markdownlint-disable -->










| Field | Type | Description | Value(s) |
|-------|------|-------------|----------|
|`interval` |Duration |Time between backups, at least one minute.  | |
|`endpoint` |string |HTTPS endpoint of the S3 service.  | |
|`region` |string |Signing region for the bucket.  | |
|`bucket` |string |Bucket for encrypted snapshots.<br>The credentials need the right to write, list and delete objects in it.<br>Add a lifecycle rule to the bucket that removes incomplete multipart uploads:<br>a node that loses power during an upload can leave one behind.  | |
|`credentialsSecret` |string |Name of an InlineDataVolumeConfig with `secret: true` and the files `accessKeyID` and `secretAccessKey`.  | |
|`keep` |int |Number of recent snapshots to keep, at least one.<br>Older snapshots of the same series are deleted after each upload.<br>If that fails, the backup still counts, and the status shows the error.<br>Snapshots of other series stay in the bucket until you delete them.  | |
|`recipients` |[]string |Public age X25519 keys. The owner of any of the private keys can decrypt the snapshots.  | |






