// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package backup

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/credentials/stscreds"
	"github.com/aws/aws-sdk-go-v2/feature/s3/manager"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	"github.com/cosi-project/runtime/pkg/controller"
	"github.com/cosi-project/runtime/pkg/safe"
	"github.com/cosi-project/runtime/pkg/state"
	"github.com/robfig/cron/v3"
	"github.com/siderolabs/gen/optional"
	"go.uber.org/zap"

	pkgetcd "github.com/siderolabs/talos/internal/pkg/etcd"
	machineconfig "github.com/siderolabs/talos/pkg/machinery/config/config"
	configresource "github.com/siderolabs/talos/pkg/machinery/resources/config"
	etcdresource "github.com/siderolabs/talos/pkg/machinery/resources/etcd"
	runtimeresource "github.com/siderolabs/talos/pkg/machinery/resources/runtime"
)

// EtcdBackupController runs on control-plane nodes and exports etcd snapshots
// to S3-compatible object storage on a cron schedule, or on manual request.
type EtcdBackupController struct {
	// mu guards cronJob and currentSchedule against concurrent access from
	// the COSI event loop and the cron goroutine.
	mu              sync.Mutex
	cronJob         *cron.Cron
	currentSchedule string
}

// Name implements controller.Controller interface.
func (ctrl *EtcdBackupController) Name() string {
	return "backup.EtcdBackupController"
}

// Inputs implements controller.Controller interface.
func (ctrl *EtcdBackupController) Inputs() []controller.Input {
	return []controller.Input{
		{
			Namespace: configresource.NamespaceName,
			Type:      configresource.MachineConfigType,
			ID:        optional.Some(configresource.ActiveID),
			Kind:      controller.InputWeak,
		},
		{
			Namespace: etcdresource.NamespaceName,
			Type:      etcdresource.MembershipStatusType,
			ID:        optional.Some(etcdresource.MembershipStatusID),
			Kind:      controller.InputWeak,
		},
		{
			Namespace: runtimeresource.NamespaceName,
			Type:      runtimeresource.EtcdBackupRequestType,
			ID:        optional.Some(runtimeresource.EtcdBackupRequestID),
			Kind:      controller.InputWeak,
		},
	}
}

// Outputs implements controller.Controller interface.
func (ctrl *EtcdBackupController) Outputs() []controller.Output {
	return []controller.Output{
		{
			Type: runtimeresource.EtcdBackupStatusType,
			Kind: controller.OutputShared,
		},
		{
			Type: runtimeresource.EtcdBackupRequestType,
			Kind: controller.OutputExclusive,
		},
	}
}

// Run implements controller.Controller interface.
func (ctrl *EtcdBackupController) Run(ctx context.Context, r controller.Runtime, logger *zap.Logger) error {
	for {
		select {
		case <-ctx.Done():
			ctrl.stopCron()

			return nil
		case <-r.EventCh():
		}

		machineConfig, err := safe.ReaderGetByID[*configresource.MachineConfig](ctx, r, configresource.ActiveID)
		if err != nil {
			if state.IsNotFoundError(err) {
				ctrl.stopCron()

				continue
			}

			return fmt.Errorf("error reading machine config: %w", err)
		}

		backupCfg := machineConfig.Config().EtcdBackupConfig()
		if backupCfg == nil {
			ctrl.stopCron()

			continue
		}

		// Check for a manual trigger request.
		manualReq, err := safe.ReaderGetByID[*runtimeresource.EtcdBackupRequest](ctx, r, runtimeresource.EtcdBackupRequestID)
		if err != nil && !state.IsNotFoundError(err) {
			return fmt.Errorf("error reading backup request: %w", err)
		}

		if manualReq != nil && manualReq.TypedSpec().Manual {
			// Clear the flag before starting the goroutine to avoid double-firing.
			if err = safe.WriterModify(ctx, r, runtimeresource.NewEtcdBackupRequest(), func(req *runtimeresource.EtcdBackupRequest) error {
				req.TypedSpec().Manual = false

				return nil
			}); err != nil {
				return fmt.Errorf("error clearing backup request: %w", err)
			}

			go ctrl.runBackup(ctx, r, logger, backupCfg)
		}

		// Reconcile the cron schedule.
		if err = ctrl.reconcileCron(ctx, r, logger, backupCfg); err != nil {
			return err
		}

		r.ResetRestartBackoff()
	}
}

func (ctrl *EtcdBackupController) reconcileCron(ctx context.Context, r controller.Runtime, logger *zap.Logger, backupCfg machineconfig.EtcdBackupConfig) error {
	ctrl.mu.Lock()
	defer ctrl.mu.Unlock()

	if ctrl.currentSchedule == backupCfg.Schedule() && ctrl.cronJob != nil {
		return nil
	}

	if ctrl.cronJob != nil {
		ctrl.cronJob.Stop()
		ctrl.cronJob = nil
	}

	ctrl.currentSchedule = backupCfg.Schedule()

	logger.Info("starting etcd backup cron", zap.String("schedule", ctrl.currentSchedule))

	c := cron.New(
		cron.WithLogger(cron.VerbosePrintfLogger(zap.NewStdLog(logger))),
		cron.WithChain(cron.SkipIfStillRunning(cron.VerbosePrintfLogger(zap.NewStdLog(logger)))),
	)

	if _, err := c.AddFunc(ctrl.currentSchedule, func() {
		ctrl.runBackup(ctx, r, logger, nil)
	}); err != nil {
		return fmt.Errorf("invalid backup schedule %q: %w", ctrl.currentSchedule, err)
	}

	c.Start()
	ctrl.cronJob = c

	return nil
}

func (ctrl *EtcdBackupController) stopCron() {
	ctrl.mu.Lock()
	defer ctrl.mu.Unlock()

	if ctrl.cronJob != nil {
		ctrl.cronJob.Stop()
		ctrl.cronJob = nil
		ctrl.currentSchedule = ""
	}
}

// runBackup performs one backup cycle: snapshot etcd and upload to S3.
// When called from the cron goroutine, backupCfg may be nil and is re-read
// from the COSI state so cron goroutines always use the current configuration.
func (ctrl *EtcdBackupController) runBackup(ctx context.Context, r controller.Runtime, logger *zap.Logger, _ machineconfig.EtcdBackupConfig) {
	// Re-read config from COSI — always use the latest version regardless of caller.
	machineConfig, err := safe.ReaderGetByID[*configresource.MachineConfig](ctx, r, configresource.ActiveID)
	if err != nil {
		logger.Error("etcd backup: cannot read machine config", zap.Error(err))

		return
	}

	cfg := machineConfig.Config().EtcdBackupConfig()
	if cfg == nil {
		return
	}

	// Check etcd membership phase.
	membership, err := safe.ReaderGetByID[*etcdresource.MembershipStatus](ctx, r, etcdresource.MembershipStatusID)
	if err != nil {
		logger.Warn("etcd backup skipped: cannot read etcd membership status", zap.Error(err))

		return
	}

	if membership.TypedSpec().Phase != etcdresource.MembershipPhaseMember {
		logger.Warn("etcd backup skipped: member not ready",
			zap.String("phase", membership.TypedSpec().Phase.String()))

		return
	}

	memberID := membership.TypedSpec().MemberID
	startedAt := time.Now().UTC()
	dest := cfg.Destination()

	keyTimestamp := formatKeyTimestamp(startedAt)

	// Node name falls back to "node-<memberID>" until a dedicated hostname resource is available.
	nodePart := "node"
	if memberID != "" {
		nodePart = "node-" + memberID
	}

	s3Key := buildS3Key(dest.Prefix(), nodePart, startedAt, keyTimestamp, memberID)
	statusID := nodePart + "." + keyTimestamp

	// Record a Running entry.
	if err = safe.WriterModify(ctx, r, runtimeresource.NewEtcdBackupStatus(statusID), func(res *runtimeresource.EtcdBackupStatus) error {
		res.TypedSpec().Node = nodePart
		res.TypedSpec().StartedAt = startedAt
		res.TypedSpec().S3Key = s3Key
		res.TypedSpec().MemberID = memberID
		res.TypedSpec().Phase = runtimeresource.EtcdBackupPhaseRunning

		return nil
	}); err != nil {
		logger.Error("etcd backup: cannot write running status", zap.Error(err))

		return
	}

	// Build the S3 client.
	s3Client, err := buildS3Client(ctx, cfg)
	if err != nil {
		ctrl.recordFailure(ctx, r, logger, statusID, "cannot build S3 client: "+err.Error())

		return
	}

	// Open etcd snapshot stream.
	etcdClient, err := pkgetcd.NewLocalClient(ctx)
	if err != nil {
		ctrl.recordFailure(ctx, r, logger, statusID, "cannot connect to etcd: "+err.Error())

		return
	}

	defer etcdClient.Close() //nolint:errcheck

	snapshotReader, err := etcdClient.Snapshot(ctx)
	if err != nil {
		ctrl.recordFailure(ctx, r, logger, statusID, "etcd snapshot failed: "+err.Error())

		return
	}

	// Pipe snapshot directly to S3 multipart upload — no temp file.
	countingRd := &countingReader{r: snapshotReader}

	uploader := manager.NewUploader(s3Client)

	if _, err = uploader.Upload(ctx, &s3.PutObjectInput{
		Bucket: aws.String(dest.Bucket()),
		Key:    aws.String(s3Key),
		Body:   countingRd,
	}); err != nil {
		ctrl.recordFailure(ctx, r, logger, statusID, "S3 upload failed: "+sanitizeError(err))

		return
	}

	completedAt := time.Now().UTC()

	if err = safe.WriterModify(ctx, r, runtimeresource.NewEtcdBackupStatus(statusID), func(res *runtimeresource.EtcdBackupStatus) error {
		res.TypedSpec().CompletedAt = completedAt
		res.TypedSpec().SizeBytes = countingRd.n
		res.TypedSpec().Phase = runtimeresource.EtcdBackupPhaseSucceeded

		return nil
	}); err != nil {
		logger.Error("etcd backup: cannot write success status", zap.Error(err))
	}

	logger.Info("etcd backup completed",
		zap.String("s3Key", s3Key),
		zap.Int64("sizeBytes", countingRd.n),
		zap.Duration("duration", completedAt.Sub(startedAt)),
	)

	// Prune old backups for this node only.
	ctrl.pruneOldBackups(ctx, s3Client, logger, cfg, dest, nodePart)
}

func (ctrl *EtcdBackupController) recordFailure(ctx context.Context, r controller.Runtime, logger *zap.Logger, statusID, msg string) {
	logger.Error("etcd backup failed", zap.String("error", msg))

	if err := safe.WriterModify(ctx, r, runtimeresource.NewEtcdBackupStatus(statusID), func(res *runtimeresource.EtcdBackupStatus) error {
		res.TypedSpec().Phase = runtimeresource.EtcdBackupPhaseFailed
		res.TypedSpec().Error = msg

		return nil
	}); err != nil {
		logger.Error("etcd backup: cannot write failure status", zap.Error(err))
	}
}

func (ctrl *EtcdBackupController) pruneOldBackups(ctx context.Context, s3Client *s3.Client, logger *zap.Logger, cfg machineconfig.EtcdBackupConfig, dest machineconfig.EtcdBackupDestination, nodePart string) {
	nodePrefix := dest.Prefix() + nodePart + "/"
	retentionCount := cfg.Retention().Count()

	var objects []types.Object

	paginator := s3.NewListObjectsV2Paginator(s3Client, &s3.ListObjectsV2Input{
		Bucket: aws.String(dest.Bucket()),
		Prefix: aws.String(nodePrefix),
	})

	for paginator.HasMorePages() {
		page, err := paginator.NextPage(ctx)
		if err != nil {
			logger.Warn("etcd backup: cannot list objects for pruning", zap.Error(err))

			return
		}

		objects = append(objects, page.Contents...)
	}

	if len(objects) <= retentionCount {
		return
	}

	// Sort by the timestamp embedded in the key name (not LastModified).
	sort.Slice(objects, func(i, j int) bool {
		return extractKeyTimestamp(aws.ToString(objects[i].Key)) < extractKeyTimestamp(aws.ToString(objects[j].Key))
	})

	toDelete := objects[:len(objects)-retentionCount]

	for i := range toDelete {
		if _, err := s3Client.DeleteObject(ctx, &s3.DeleteObjectInput{
			Bucket: aws.String(dest.Bucket()),
			Key:    toDelete[i].Key,
		}); err != nil {
			logger.Warn("etcd backup: cannot delete old snapshot",
				zap.Stringp("key", toDelete[i].Key),
				zap.Error(err),
			)
		}
	}

	logger.Info("etcd backup: pruned old snapshots",
		zap.Int("deleted", len(toDelete)),
		zap.Int("retained", retentionCount),
	)
}

// buildS3Client constructs an S3 client from the backup destination config.
func buildS3Client(ctx context.Context, cfg machineconfig.EtcdBackupConfig) (*s3.Client, error) {
	dest := cfg.Destination()

	var httpClient *http.Client

	if dest.TLSCACert() != "" {
		pool, err := x509.SystemCertPool()
		if err != nil {
			pool = x509.NewCertPool()
		}

		if !pool.AppendCertsFromPEM([]byte(dest.TLSCACert())) {
			return nil, fmt.Errorf("etcd backup: failed to parse tlsCACert")
		}

		httpClient = &http.Client{
			Transport: &http.Transport{
				TLSClientConfig: &tls.Config{
					RootCAs:    pool,
					MinVersion: tls.VersionTLS12,
				},
			},
		}
	}

	awsOpts := []func(*awsconfig.LoadOptions) error{
		awsconfig.WithRegion(dest.Region()),
	}

	if httpClient != nil {
		awsOpts = append(awsOpts, awsconfig.WithHTTPClient(httpClient))
	}

	creds := dest.Credentials()

	if creds != nil && creds.AccessKeyID() != "" {
		// Option A: static credentials.
		awsOpts = append(awsOpts, awsconfig.WithCredentialsProvider(
			credentials.NewStaticCredentialsProvider(creds.AccessKeyID(), creds.SecretAccessKey(), ""),
		))
	} else if creds != nil && creds.RoleARN() != "" {
		// Option B: IRSA / OIDC web identity.
		// Load a base config first (for the STS client), then overlay the web identity provider.
		baseCfg, err := awsconfig.LoadDefaultConfig(ctx, awsOpts...)
		if err != nil {
			return nil, fmt.Errorf("etcd backup: cannot load AWS config for web identity: %w", err)
		}

		stsClient := sts.NewFromConfig(baseCfg)

		var webIdentityProvider aws.CredentialsProvider

		if creds.WebIdentityTokenFile() != "" {
			webIdentityProvider = stscreds.NewWebIdentityRoleProvider(stsClient, creds.RoleARN(),
				stscreds.IdentityTokenFile(creds.WebIdentityTokenFile()),
			)
		} else {
			// No token file: fall back to the IMDS OIDC endpoint (EKS Pod Identity / IRSA via node).
			webIdentityProvider = stscreds.NewWebIdentityRoleProvider(stsClient, creds.RoleARN(),
				stscreds.IdentityTokenFile(""),
			)
		}

		awsOpts = append(awsOpts, awsconfig.WithCredentialsProvider(webIdentityProvider))
	}
	// Option C: no credentials set → SDK default chain reaches IMDS / instance profile.

	awsCfg, err := awsconfig.LoadDefaultConfig(ctx, awsOpts...)
	if err != nil {
		return nil, fmt.Errorf("etcd backup: cannot load AWS config: %w", err)
	}

	s3Opts := []func(*s3.Options){
		func(o *s3.Options) {
			o.UsePathStyle = dest.PathStyle()

			if dest.Endpoint() != "" {
				o.BaseEndpoint = aws.String(dest.Endpoint())
			}
		},
	}

	return s3.NewFromConfig(awsCfg, s3Opts...), nil
}

// formatKeyTimestamp returns an RFC3339-compact timestamp safe for use in S3 keys
// and Kubernetes resource names: colons replaced with hyphens, all letters lowercased.
func formatKeyTimestamp(t time.Time) string {
	s := t.UTC().Format(time.RFC3339)
	s = strings.ReplaceAll(s, ":", "-")
	s = strings.ToLower(s)

	return s
}

// buildS3Key constructs the full S3 object key for a snapshot.
func buildS3Key(prefix, nodePart string, t time.Time, keyTimestamp, memberID string) string {
	return fmt.Sprintf("%s%s/%04d/%02d/%02d/%s-%s.etcd.snapshot",
		prefix, nodePart,
		t.Year(), int(t.Month()), t.Day(),
		keyTimestamp, memberID,
	)
}

// extractKeyTimestamp returns the timestamp portion of a snapshot key for sorting.
func extractKeyTimestamp(key string) string {
	parts := strings.Split(key, "/")
	if len(parts) == 0 {
		return ""
	}

	filename := parts[len(parts)-1]
	// filename: <timestamp>-<memberID>.etcd.snapshot
	if idx := strings.LastIndex(filename, "-"); idx > 0 {
		return filename[:idx]
	}

	return filename
}

// sanitizeError strips any URL from an error string to avoid leaking credentials
// that might appear in S3 endpoint URLs.
func sanitizeError(err error) string {
	msg := err.Error()

	for _, scheme := range []string{"https://", "http://"} {
		if idx := strings.Index(msg, scheme); idx >= 0 {
			end := strings.IndexByte(msg[idx:], ' ')
			if end >= 0 {
				msg = msg[:idx] + "<endpoint>" + msg[idx+end:]
			} else {
				msg = msg[:idx] + "<endpoint>"
			}
		}
	}

	return msg
}

// countingReader wraps an io.Reader and tracks how many bytes were read.
type countingReader struct {
	r io.Reader
	n int64
}

func (cr *countingReader) Read(p []byte) (int, error) {
	n, err := cr.r.Read(p)
	cr.n += int64(n)

	return n, err
}
