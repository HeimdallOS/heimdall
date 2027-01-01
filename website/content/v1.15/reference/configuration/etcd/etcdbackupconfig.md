---
description: |
    EtcdBackupConfig schedules encrypted snapshots at UTC intervals.
    One control plane node takes each etcd snapshot, encrypts it with age and uploads it to S3.

    The objects are named `heimdall/<cluster>/<series>/<time>-<random>.db.age`.
    `<cluster>` is the cluster ID in unpadded URL-safe Base64.
    Every new and every restored etcd cluster starts a new series.

    The encryption does not prove where a snapshot comes from, because anyone can encrypt with a public key.
    So each object has an HMAC-SHA256 in its metadata, as `heimdall-hmac-sha256`.
    It covers the name of the object and the encrypted content.
    `talosctl bootstrap` checks it before it decrypts the snapshot, and refuses an object that was changed or renamed.
    The bucket does not get the HMAC key: keep a copy of it, together with the age identity, outside the cluster.

    The credentials on the nodes can overwrite the snapshots, so protect the snapshots in the bucket as well.
    Turn on versioning, or object lock if the service has it: earlier versions then survive, and you can bring them back.
title: EtcdBackupConfig
---

<!-- markdownlint-disable -->










| Field | Type | Description | Value(s) |
|-------|------|-------------|----------|
|`interval` |Duration |Time between backups, at least one minute.  | |
|`endpoint` |string |HTTPS endpoint of the S3 service.  | |
|`region` |string |Signing region for the bucket.  | |
|`bucket` |string |Bucket for encrypted snapshots.<br>The credentials need the right to write objects in it and to abort multipart uploads.<br>With `keep` they also need the right to list and delete objects.<br>Add a lifecycle rule to the bucket that removes incomplete multipart uploads:<br>a node that loses power during an upload can leave one behind.  | |
|`credentialsSecret` |string |Name of an InlineDataVolumeConfig with `secret: true` and the files `accessKeyID`, `secretAccessKey` and `hmacKey`.<br>`hmacKey` is a random text of at least 32 characters, for example the output of `openssl rand -hex 32`.<br>Every control plane node needs the same one.  | |
|`keep` |int |Number of recent snapshots to keep.<br>If it is not set, the nodes never delete a snapshot, and their credentials do not need the right to do so.<br>Then a lifecycle rule in the bucket has to remove the old ones.<br>Such a rule also runs while the backups fail, so give yourself enough time to notice that.<br><br>With a number, the nodes delete older snapshots of the same series after each upload.<br>Anyone who gets the credentials from a node can then delete all backups.<br>If the deletion fails, the backup still counts, and the node logs a warning.<br>Snapshots of other series stay in the bucket until you delete them.<br><br>With versioning or object lock in the bucket, a deleted snapshot is only hidden.<br>Some services refuse to delete it instead, and then the node logs the warning after every backup.<br>In both cases only a lifecycle rule frees the space.  | |
|`recipients` |[]string |Public age X25519 keys. The owner of any of the private keys can decrypt the snapshots.  | |






