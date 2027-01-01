// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

// Package backup implements the etcd backup controller that exports snapshots
// to S3-compatible object storage on a cron schedule.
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
	"github.com/aws/aws-sdk-go-v2/feature/s3/transfermanager"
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

		if err := ctrl.reconcile(ctx, r, logger); err != nil {
			return err
		}

		r.ResetRestartBackoff()
	}
}

// reconcile is called on every COSI event. It reads the current config, handles
// a manual trigger if one is pending, and synchronizes the cron schedule.
func (ctrl *EtcdBackupController) reconcile(ctx context.Context, r controller.Runtime, logger *zap.Logger) error {
	machineConfig, err := safe.ReaderGetByID[*configresource.MachineConfig](ctx, r, configresource.ActiveID)
	if err != nil {
		if state.IsNotFoundError(err) {
			ctrl.stopCron()

			return nil
		}

		return fmt.Errorf("error reading machine config: %w", err)
	}

	backupCfg := machineConfig.Config().EtcdBackupConfig()
	if backupCfg == nil {
		ctrl.stopCron()

		return nil
	}

	if err := ctrl.handleManualTrigger(ctx, r, logger, backupCfg); err != nil {
		return err
	}

	return ctrl.reconcileCron(ctx, r, logger, backupCfg)
}

// handleManualTrigger checks the EtcdBackupRequest singleton and fires a backup
// goroutine if the manual flag is set, then clears the flag.
func (ctrl *EtcdBackupController) handleManualTrigger(ctx context.Context, r controller.Runtime, logger *zap.Logger, backupCfg machineconfig.EtcdBackupConfig) error {
	manualReq, err := safe.ReaderGetByID[*runtimeresource.EtcdBackupRequest](ctx, r, runtimeresource.EtcdBackupRequestID)
	if err != nil {
		if state.IsNotFoundError(err) {
			return nil
		}

		return fmt.Errorf("error reading backup request: %w", err)
	}

	if !manualReq.TypedSpec().Manual {
		return nil
	}

	// Clear the flag before starting the goroutine to avoid double-firing.
	if err := safe.WriterModify(ctx, r, runtimeresource.NewEtcdBackupRequest(), func(req *runtimeresource.EtcdBackupRequest) error {
		req.TypedSpec().Manual = false

		return nil
	}); err != nil {
		return fmt.Errorf("error clearing backup request: %w", err)
	}

	go ctrl.runBackup(ctx, r, logger, backupCfg)

	return nil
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
	cfg, memberID, ok := ctrl.prepareBackup(ctx, r, logger)
	if !ok {
		return
	}

	dest := cfg.Destination()
	startedAt := time.Now().UTC()
	keyTimestamp := formatKeyTimestamp(startedAt)

	// Node name falls back to "node-<memberID>" until a dedicated hostname resource is available.
	nodePart := "node"
	if memberID != "" {
		nodePart = "node-" + memberID
	}

	s3Key := buildS3Key(dest.Prefix(), nodePart, startedAt, keyTimestamp, memberID)
	statusID := nodePart + "." + keyTimestamp

	if err := ctrl.writeStatus(ctx, r, statusID, func(res *runtimeresource.EtcdBackupStatus) {
		res.TypedSpec().Node = nodePart
		res.TypedSpec().StartedAt = startedAt
		res.TypedSpec().S3Key = s3Key
		res.TypedSpec().MemberID = memberID
		res.TypedSpec().Phase = runtimeresource.EtcdBackupPhaseRunning
	}); err != nil {
		logger.Error("etcd backup: cannot write running status", zap.Error(err))

		return
	}

	sizeBytes, uploadErr := ctrl.uploadSnapshot(ctx, cfg, dest, s3Key)
	if uploadErr != nil {
		ctrl.recordFailure(ctx, r, logger, statusID, uploadErr.Error())

		return
	}

	completedAt := time.Now().UTC()

	if err := ctrl.writeStatus(ctx, r, statusID, func(res *runtimeresource.EtcdBackupStatus) {
		res.TypedSpec().CompletedAt = completedAt
		res.TypedSpec().SizeBytes = sizeBytes
		res.TypedSpec().Phase = runtimeresource.EtcdBackupPhaseSucceeded
	}); err != nil {
		logger.Error("etcd backup: cannot write success status", zap.Error(err))
	}

	logger.Info("etcd backup completed",
		zap.String("s3Key", s3Key),
		zap.Int64("sizeBytes", sizeBytes),
		zap.Duration("duration", completedAt.Sub(startedAt)),
	)

	s3Client, err := buildS3Client(ctx, cfg)
	if err == nil {
		ctrl.pruneOldBackups(ctx, s3Client, logger, cfg, dest, nodePart)
	}
}

// prepareBackup reads the current config and etcd membership, returning false when the backup
// should be skipped (config gone, etcd not a member).
func (ctrl *EtcdBackupController) prepareBackup(ctx context.Context, r controller.Runtime, logger *zap.Logger) (machineconfig.EtcdBackupConfig, string, bool) {
	machineConfig, err := safe.ReaderGetByID[*configresource.MachineConfig](ctx, r, configresource.ActiveID)
	if err != nil {
		logger.Error("etcd backup: cannot read machine config", zap.Error(err))

		return nil, "", false
	}

	cfg := machineConfig.Config().EtcdBackupConfig()
	if cfg == nil {
		return nil, "", false
	}

	membership, err := safe.ReaderGetByID[*etcdresource.MembershipStatus](ctx, r, etcdresource.MembershipStatusID)
	if err != nil {
		logger.Warn("etcd backup skipped: cannot read etcd membership status", zap.Error(err))

		return nil, "", false
	}

	if membership.TypedSpec().Phase != etcdresource.MembershipPhaseMember {
		logger.Warn("etcd backup skipped: member not ready",
			zap.String("phase", membership.TypedSpec().Phase.String()))

		return nil, "", false
	}

	return cfg, membership.TypedSpec().MemberID, true
}

// uploadSnapshot streams an etcd snapshot directly to S3 and returns the number of bytes uploaded.
func (ctrl *EtcdBackupController) uploadSnapshot(ctx context.Context, cfg machineconfig.EtcdBackupConfig, dest machineconfig.EtcdBackupDestination, s3Key string) (int64, error) {
	awsCfg, err := buildAWSConfig(ctx, cfg)
	if err != nil {
		return 0, fmt.Errorf("cannot build AWS config: %w", err)
	}

	etcdClient, err := pkgetcd.NewLocalClient(ctx)
	if err != nil {
		return 0, fmt.Errorf("cannot connect to etcd: %w", err)
	}

	defer etcdClient.Close() //nolint:errcheck

	snapshotReader, err := etcdClient.Snapshot(ctx)
	if err != nil {
		return 0, fmt.Errorf("etcd snapshot failed: %w", err)
	}

	countingRd := &countingReader{r: snapshotReader}

	s3Client := buildS3ClientFromConfig(awsCfg, dest)
	tm := transfermanager.New(s3Client)

	if _, err = tm.UploadObject(ctx, &transfermanager.UploadObjectInput{
		Bucket: aws.String(dest.Bucket()),
		Key:    aws.String(s3Key),
		Body:   countingRd,
	}); err != nil {
		return 0, fmt.Errorf("%s", sanitizeError(err))
	}

	return countingRd.n, nil
}

func (ctrl *EtcdBackupController) writeStatus(ctx context.Context, r controller.Runtime, statusID string, fn func(*runtimeresource.EtcdBackupStatus)) error {
	if err := safe.WriterModify(ctx, r, runtimeresource.NewEtcdBackupStatus(statusID), func(res *runtimeresource.EtcdBackupStatus) error {
		fn(res)

		return nil
	}); err != nil {
		return fmt.Errorf("writeStatus: %w", err)
	}

	return nil
}

func (ctrl *EtcdBackupController) recordFailure(ctx context.Context, r controller.Runtime, logger *zap.Logger, statusID, msg string) {
	logger.Error("etcd backup failed", zap.String("error", msg))

	if err := ctrl.writeStatus(ctx, r, statusID, func(res *runtimeresource.EtcdBackupStatus) {
		res.TypedSpec().Phase = runtimeresource.EtcdBackupPhaseFailed
		res.TypedSpec().Error = msg
	}); err != nil {
		logger.Error("etcd backup: cannot write failure status", zap.Error(err))
	}
}

func (ctrl *EtcdBackupController) pruneOldBackups(
	ctx context.Context,
	s3Client *s3.Client,
	logger *zap.Logger,
	cfg machineconfig.EtcdBackupConfig,
	dest machineconfig.EtcdBackupDestination,
	nodePart string,
) {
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

	ctrl.deleteOldObjects(ctx, s3Client, logger, dest.Bucket(), objects[:len(objects)-retentionCount], retentionCount)
}

func (ctrl *EtcdBackupController) deleteOldObjects(ctx context.Context, s3Client *s3.Client, logger *zap.Logger, bucket string, toDelete []types.Object, retentionCount int) {
	for i := range toDelete {
		if _, err := s3Client.DeleteObject(ctx, &s3.DeleteObjectInput{
			Bucket: aws.String(bucket),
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

// buildAWSConfig constructs an aws.Config from the backup configuration.
func buildAWSConfig(ctx context.Context, cfg machineconfig.EtcdBackupConfig) (aws.Config, error) {
	awsOpts, err := buildAWSOptions(ctx, cfg.Destination())
	if err != nil {
		return aws.Config{}, err
	}

	awsCfg, err := awsconfig.LoadDefaultConfig(ctx, awsOpts...)
	if err != nil {
		return aws.Config{}, fmt.Errorf("etcd backup: cannot load AWS config: %w", err)
	}

	return awsCfg, nil
}

// buildS3Client constructs an S3 client including AWS config setup.
func buildS3Client(ctx context.Context, cfg machineconfig.EtcdBackupConfig) (*s3.Client, error) {
	awsCfg, err := buildAWSConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}

	return buildS3ClientFromConfig(awsCfg, cfg.Destination()), nil
}

// buildS3ClientFromConfig constructs an s3.Client from a pre-built aws.Config and destination settings.
func buildS3ClientFromConfig(awsCfg aws.Config, dest machineconfig.EtcdBackupDestination) *s3.Client {
	return s3.NewFromConfig(awsCfg, func(o *s3.Options) {
		o.UsePathStyle = dest.PathStyle()

		if dest.Endpoint() != "" {
			o.BaseEndpoint = aws.String(dest.Endpoint())
		}
	})
}

// buildAWSOptions constructs the aws.LoadOptions slice from the destination config.
func buildAWSOptions(ctx context.Context, dest machineconfig.EtcdBackupDestination) ([]func(*awsconfig.LoadOptions) error, error) {
	awsOpts := []func(*awsconfig.LoadOptions) error{
		awsconfig.WithRegion(dest.Region()),
	}

	if dest.TLSCACert() != "" {
		httpClient, err := buildHTTPClientWithCA(dest.TLSCACert())
		if err != nil {
			return nil, err
		}

		awsOpts = append(awsOpts, awsconfig.WithHTTPClient(httpClient))
	}

	creds := dest.Credentials()

	switch {
	case creds != nil && creds.AccessKeyID() != "":
		// Option A: static credentials.
		awsOpts = append(awsOpts, awsconfig.WithCredentialsProvider(
			credentials.NewStaticCredentialsProvider(creds.AccessKeyID(), creds.SecretAccessKey(), ""),
		))
	case creds != nil && creds.RoleARN() != "":
		// Option B: IRSA / OIDC web identity.
		provider, err := buildWebIdentityProvider(ctx, awsOpts, creds)
		if err != nil {
			return nil, err
		}

		awsOpts = append(awsOpts, awsconfig.WithCredentialsProvider(provider))
	}
	// Option C: no credentials set -> SDK default chain reaches IMDS / instance profile.

	return awsOpts, nil
}

func buildHTTPClientWithCA(caCert string) (*http.Client, error) {
	pool, err := x509.SystemCertPool()
	if err != nil {
		pool = x509.NewCertPool()
	}

	if !pool.AppendCertsFromPEM([]byte(caCert)) {
		return nil, fmt.Errorf("etcd backup: failed to parse tlsCACert")
	}

	return &http.Client{
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{
				RootCAs:    pool,
				MinVersion: tls.VersionTLS12,
			},
		},
	}, nil
}

func buildWebIdentityProvider(ctx context.Context, awsOpts []func(*awsconfig.LoadOptions) error, creds machineconfig.EtcdBackupCredentials) (aws.CredentialsProvider, error) {
	baseCfg, err := awsconfig.LoadDefaultConfig(ctx, awsOpts...)
	if err != nil {
		return nil, fmt.Errorf("etcd backup: cannot load AWS config for web identity: %w", err)
	}

	stsClient := sts.NewFromConfig(baseCfg)

	return stscreds.NewWebIdentityRoleProvider(stsClient, creds.RoleARN(),
		stscreds.IdentityTokenFile(creds.WebIdentityTokenFile()),
	), nil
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

	if err != nil {
		return n, fmt.Errorf("read: %w", err)
	}

	return n, nil
}
