# Design 0006: scheduled etcd backups to S3-compatible storage
Status: implemented
Tracking: roadmap item 5

## Summary

A new machine configuration document, `EtcdBackupConfig`, tells every control plane node to export a snapshot of its local etcd data to S3-compatible object storage on a schedule.
The snapshot is streamed directly from the etcd gRPC API to the destination bucket without touching the node's filesystem.
Any S3-compatible endpoint is supported — AWS S3, MinIO, Ceph RGW, Cloudflare R2, Garage, and others.
Credentials are either static (access key + secret) or workload-identity-based (IRSA on AWS, Pod Identity on Azure, Workload Identity on GCP, or any OIDC-compatible provider), or implicit (EC2 instance profile / node IAM role).
The status of the latest backup and a configurable number of previous ones is visible as a read-only Kubernetes resource, `EtcdBackup`, served by the node API (`node.heimdallos.dev/v1alpha1`).

## Why

A control plane node holds the only copy of etcd data.
A cluster whose etcd data is corrupted or lost cannot be recovered without a prior snapshot.
Talos already exposes `rpc EtcdSnapshot` that streams the snapshot to the caller; the missing piece is a scheduler that calls it on a schedule and stores the result in durable object storage, plus a way to see the backup status from kubectl without logging into a node.

Automated backups to object storage are table stakes for any production Kubernetes distribution.
The goal is to ship a working default that requires no external agent, no sidecar and no CRD controller running in the workload plane.

## Goals

- A control plane node backs up its etcd data to a configured S3-compatible bucket on a cron schedule.
- No dependency on the Kubernetes API or on cluster health: the backup runs as long as etcd is healthy, even if the API server is down.
- Any S3-compatible endpoint works, not only AWS.
- Both static credentials (access key + secret key) and workload / federated identity work out of the box, as does the implicit EC2 instance profile.
- The status of every backup (time, size, error if any) is readable with `kubectl get etcdbackups`.
- A manual backup is triggered by creating an `EtcdBackup` resource with `spec.manual: true`.
- Retention: the operator specifies how many snapshots to keep; older ones are deleted automatically.
- A restore (uploading a snapshot back to etcd) uses the existing `etcdrecoveries` resource (PR #296, pending merge) and is outside the scope of this design.
- The configuration format stays compatible with Talos: `EtcdBackupConfig` is an additional document in the same machine configuration file; a node running upstream Talos ignores it.

## Non-goals

- Backing up Kubernetes API objects or etcd of user workloads.
- Restoring from a backup automatically (that is a separate operator-level concern).
- Encrypting snapshots at rest beyond what the destination bucket's server-side encryption provides.
- Supporting backup destinations other than S3-compatible storage (NFS, GCS native, Azure Blob) in v1.
- Cross-region replication of backups.

## Design

### Configuration document

A new document kind `EtcdBackupConfig` is added to the `etcd` config type package
(`pkg/machinery/config/types/etcd/`), following the same conventions as `EtcdMemberConfig`.
It implements `container.ControlplaneOnlyConfig` and `container.V1Alpha1ConflictValidator`, the same set as `EtcdMemberConfig`.

```yaml
apiVersion: v1alpha1
kind: EtcdBackupConfig
schedule: "0 */6 * * *"          # standard cron expression; required
destination:
  bucket: my-cluster-backups      # required
  endpoint: https://minio.example.com  # optional; omit for AWS; set for MinIO/R2/Ceph/etc.
  prefix: heimdall/prod/          # optional; trailing slash recommended
  region: eu-central-1           # optional; required by AWS, ignored by most others
  pathStyle: false               # optional; set true for MinIO and Ceph RGW
  credentials:
    # Option A — static access key (stored in machine config, encrypted at rest by Talos TPM/KMS)
    accessKeyID: AKIAIOSFODNN7EXAMPLE
    secretAccessKey: wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY

    # Option B — IRSA / OIDC web identity
    # roleARN is required; webIdentityTokenFile points to a file on the node filesystem.
    # The file must be provisioned via EtcFileConfig or an extension; Talos has a read-only rootfs.
    roleARN: arn:aws:iam::123456789012:role/heimdall-backup
    webIdentityTokenFile: /var/run/secrets/tokens/s3-token  # optional; if absent, uses IMDS OIDC

    # Option C — EC2 instance profile / node IAM role (implicit)
    # Leave credentials absent entirely; the SDK fetches credentials from IMDS automatically.
  tlsCACert: |                    # optional PEM; needed when destination uses an internal CA
    -----BEGIN CERTIFICATE-----
    ...
    -----END CERTIFICATE-----
retention:
  count: 48                # keep the 48 most recent snapshots per node; default 24
```

#### Credential resolution order

The backup controller resolves credentials in this order, stopping at the first match:

1. Static `accessKeyID` + `secretAccessKey` — `aws/credentials.NewStaticCredentialsProvider`.
2. Web identity / OIDC: `roleARN` is present — `stscreds.WebIdentityRoleProvider` with the token file if set, otherwise relying on the IMDS OIDC endpoint.  Calls `sts:AssumeRoleWithWebIdentity`.  Covers AWS IRSA and any OIDC-compatible provider.
3. EC2 IMDS (instance profile / node IAM role) — implicit fallback via `aws/config.LoadDefaultConfig` without explicit credentials; the SDK's default chain reaches IMDS automatically.

The controller refreshes short-lived credentials before they expire without restarting.
Static credentials are held in memory only and are never written to any log or status resource.
SDK request logging (`aws.ClientLogMode`) is not enabled; requests are never logged in full.

### Backup controller

A new COSI controller, `backup.EtcdBackupController`, runs inside machined on control plane nodes.

```
Inputs (weak):  config.MachineConfig  (config.NamespaceName, ID: config.ActiveID)
                etcd.MembershipStatus (etcd.NamespaceName,   ID: etcd.MembershipStatusID)
Outputs (exclusive): runtime.EtcdBackupStatus (runtime.NamespaceName)
```

The controller reads `EtcdBackupConfig` via `machineConfig.Config().EtcdBackupConfig()` — the same pattern as `etcd.ConfigController` uses for `EtcdMemberConfig()`.

#### Cron lifecycle

The controller maintains a single `*cron.Cron` instance with `cron.SkipIfStillRunning(logger)` to prevent overlapping uploads.  On every `EventCh()` wake:

- If `EtcdBackupConfig` is absent, stop the cron (if running) and return.
- If the schedule string changed, stop the old cron and start a new one with the new schedule.
- If the schedule is the same, leave the cron running.

When a manual backup is requested (see nodeapi section), the controller fires the backup function immediately in a separate goroutine, also guarded by the same skip-if-still-running mutex.

#### Backup function

Called on each cron tick and on manual request:

1. Read `etcd.MembershipStatus`; skip if `Phase != MembershipPhaseMember`.  Record an error entry in `EtcdBackupStatus`.
2. Open a streaming gRPC call to the local machined Unix socket: `EtcdSnapshot({}) → stream common.Data`.
3. Pipe the stream into an S3 multipart upload via `aws-sdk-go-v2/feature/s3/manager.Uploader` with `PartSize: 64 MiB`.  The uploader reads from an `io.Reader` backed by the gRPC stream; no temporary file is written.  The upload is bound to the controller context so that a machined shutdown or a config change that restarts the cron aborts the in-progress upload via S3 `AbortMultipartUpload`.
4. On success, create a new `EtcdBackupStatus` COSI resource with: timestamp (UTC), size in bytes, S3 key, node name, etcd member ID (`etcd.MembershipStatus.MemberID`).
5. Prune: list objects under `<prefix><node-name>/` only (not the full prefix, to avoid racing with other control-plane nodes).  Sort by the timestamp embedded in the key name (not `LastModified`).  Delete all but the most recent `retention.count` objects.

#### S3 key format

```
<prefix><node-name>/<year>/<month>/<day>/<RFC3339-compact>-<member-id>.etcd.snapshot
```

RFC3339-compact replaces `:` with `-` and removes the `T` separator so the key is a valid Kubernetes resource name component: e.g., `2025-07-14t06-00-00z`.

Example: `heimdall/prod/cp-1/2025/07/14/2025-07-14t06-00-00z-a1b2c3d4e5f6.etcd.snapshot`

#### S3 client construction

`aws-sdk-go-v2/service/s3` is already in `go.sum` as a transitive dep; it is promoted to a direct dep.  `aws-sdk-go-v2/feature/s3/manager` and `aws-sdk-go-v2/credentials` are added as direct deps.  No other new S3 library is introduced.

The custom endpoint (for MinIO, Ceph, R2) is set via `s3.Options.BaseEndpoint` (sdk v2 native; the deprecated `aws.EndpointResolverWithOptionsFunc` is not used).  Path-style access is set via `s3.Options.UsePathStyle`.

When `tlsCACert` is set in the config, the backup controller builds a custom `*tls.Config` that appends the PEM bundle to the system pool and passes it to the HTTP transport.  There is no option to skip certificate verification.

### EtcdBackup kubectl resource

A new resource `etcdbackups` is served by the node API (`node.heimdallos.dev/v1alpha1`).

#### Read path (list / get)

```
kubectl get etcdbackups
```

The handler reads `EtcdBackupStatus` COSI resources from the runtime namespace and projects them as Kubernetes list/get responses.  All observable data lives in `status`; `spec` is used only for the write path.

| Field | Type | Description |
|---|---|---|
| `status.node` | string | node hostname |
| `status.startedAt` | metav1.Time | when the backup started |
| `status.completedAt` | metav1.Time | when the upload finished |
| `status.sizeBytes` | int64 | snapshot size |
| `status.s3Key` | string | full S3 key (bucket name excluded) |
| `status.memberID` | string | etcd member ID in hex |
| `status.phase` | string | `Succeeded` / `Failed` / `Running` |
| `status.error` | string | error message if `Failed`; never contains credentials |

`metadata.name` is `<node>.<RFC3339-compact>`, e.g., `cp-1.2025-07-14t06-00-00z` — valid under Kubernetes name rules (`[a-z0-9][a-z0-9.\-]*`, max 253 chars).

#### Write path (manual trigger)

```yaml
apiVersion: node.heimdallos.dev/v1alpha1
kind: EtcdBackup
metadata:
  name: cp-1.manual
spec:
  manual: true
```

`kubectl create` on this resource sets a flag in a dedicated COSI resource `EtcdBackupRequest` (namespace `runtime`, singleton ID `backup-request`) which the controller reads on its next `EventCh()` wake (within one second).  The controller clears the flag after it starts the backup goroutine.

Dry-run (`kubectl create --dry-run=server`) returns the expected S3 key and the etcd data size from `EtcdStatus` without initiating an upload.

#### RBAC

| Operation | Role required |
|---|---|
| `get`, `list` on `etcdbackups` | `os:reader` |
| `create` on `etcdbackups` (manual trigger) | `os:operator` |

### Security

- Static credentials are part of the machine configuration.  Talos encrypts machine configuration at rest (TPM-sealed or KMS-sealed).  The `secretAccessKey` is never written to any COSI resource, log line, or status field.  SDK request logging is disabled.
- `EtcdBackup` status exposes the S3 key but not the bucket name, endpoint URL, or any credential.  Error messages from the SDK that include URLs are scrubbed before being stored.
- The gRPC call to `EtcdSnapshot` goes over the local Unix socket; no TLS is needed.
- S3 uploads use TLS.  The server certificate is verified against the system trust bundle, optionally extended with `tlsCACert`.  There is no option to skip verification.
- Dangling multipart uploads on machined restart: the upload is tied to the controller context, so cancellation calls `AbortMultipartUpload`.  Operators are additionally advised to set a bucket lifecycle rule to expire incomplete multipart uploads after 24 hours, as a safety net.

## Compatibility

`EtcdBackupConfig` is an additional document in the machine configuration file.
A node running upstream Talos silently ignores unknown document kinds (the registry returns `nil` for unknown kinds).
No existing API, field, or behaviour is changed.

The `etcdbackups` resource is a new kind in the existing API group.  There is a short window after upgrade where kube-apiserver discovery may not yet list the new resource; this resolves on the next `registerInterval` cycle in `register.go`.

## New dependencies

| Module | Version | Reason |
|---|---|---|
| `github.com/aws/aws-sdk-go-v2/service/s3` | promote from indirect | S3 API calls |
| `github.com/aws/aws-sdk-go-v2/feature/s3/manager` | add direct | multipart upload without temp file |
| `github.com/aws/aws-sdk-go-v2/credentials` | promote from indirect | static credential provider |
| `github.com/aws/aws-sdk-go-v2/service/sts` | promote from indirect | IRSA/OIDC AssumeRoleWithWebIdentity |
| `github.com/aws/aws-sdk-go-v2/config` | already direct | default credential chain / IMDS |
| `github.com/robfig/cron/v3` | add direct | cron schedule parsing and execution |

`robfig/cron/v3` is not currently in `go.sum` and must be added.  It is the de-facto standard cron library for Go, is actively maintained, and adds approximately 150 KB to the binary.  The alternative would be implementing a cron parser from scratch, which is not justified for this feature.

## Implementation plan

| File | Action |
|---|---|
| `pkg/machinery/config/types/etcd/backup.go` | new — `EtcdBackupConfig` document type and validation |
| `pkg/machinery/config/types/etcd/etcd.go` | update `//go:generate` directives for docgen and deep-copy |
| `pkg/machinery/config/types/etcd/deep_copy.generated.go` | regenerated |
| `pkg/machinery/config/types/etcd/etcd_doc.go` | regenerated |
| `pkg/machinery/config/config/etcd.go` | new — `EtcdBackupConfig` interface |
| `pkg/machinery/config/config/config.go` | add `EtcdBackupConfig() EtcdBackupConfig` to `Config` interface |
| `pkg/machinery/config/container/container.go` | add `findMatchingDocs` implementation of `EtcdBackupConfig()` |
| `pkg/machinery/config/types/v1alpha1/v1alpha1_etcd_bridge.go` | add nil-returning stub for `EtcdBackupConfig()` |
| `pkg/machinery/resources/runtime/etcd_backup_status.go` | new — COSI resource for backup status entries |
| `pkg/machinery/resources/runtime/etcd_backup_request.go` | new — singleton COSI resource for manual trigger flag |
| `internal/app/machined/pkg/controllers/backup/etcd_backup.go` | new — backup controller |
| `internal/app/machined/pkg/controllers/backup/etcd_backup_internal_test.go` | new — unit tests |
| `internal/app/machined/pkg/runtime/v1alpha2/v1alpha2_controller.go` | register `&backup.EtcdBackupController{}` |
| `internal/app/nodeapi/etcdbackups.go` | new — nodeapi handler |
| `internal/app/nodeapi/api.go`, `kinds.go`, `server.go`, `register.go` | add `etcdbackups` resource |
| `go.mod` | add `robfig/cron/v3`; promote s3/manager, credentials, sts to direct |
| `tests/scenarios/backup/` | new — integration scenarios |
