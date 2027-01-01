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

// backupMeta holds the precomputed values needed to start a backup run.
type backupMeta struct {
	cfg       machineconfig.EtcdBackupConfig
	dest      machineconfig.EtcdBackupDestination
	nodePart  string
	memberID  string
	s3Key     string
	statusID  string
	startedAt time.Time
}

// backupResult carries the outcome of one completed backup run to the event loop.
type backupResult struct {
	statusID    string
	startedAt   time.Time
	completedAt time.Time
	sizeBytes   int64
	phase       runtimeresource.EtcdBackupPhase
	errMsg      string // empty on success; never contains credentials
}

// EtcdBackupController runs on control-plane nodes and exports etcd snapshots
// to S3-compatible object storage on a cron schedule, or on manual request.
//
// Concurrency contract:
//   - All reads/writes to controller.Runtime happen exclusively from the Run event loop.
//   - Cron goroutines never call r; they only send to backupTriggerCh.
//   - ctrl.mu guards cronJob and currentSchedule. stopCron releases mu before
//     waiting on cronJob.Stop() to avoid deadlocking with cron goroutines.
type EtcdBackupController struct {
	mu              sync.Mutex
	cronJob         *cron.Cron
	currentSchedule string

	// backupTriggerCh is written by cron goroutines to request a backup.
	// The event loop drains it and calls startBackupGoroutine directly.
	backupTriggerCh chan struct{}

	// backupResultCh receives results from backup goroutines so the event loop
	// can write to controller.Runtime safely.
	backupResultCh chan backupResult

	// backupRunning is true while a backup goroutine is in flight, guarded by mu.
	backupRunning bool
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
	ctrl.backupTriggerCh = make(chan struct{}, 1)
	ctrl.backupResultCh = make(chan backupResult, 8)

	for {
		select {
		case <-ctx.Done():
			ctrl.stopCron()

			return nil

		case res := <-ctrl.backupResultCh:
			// A backup goroutine finished. Write its result from the event loop.
			if err := ctrl.applyResult(ctx, r, logger, res); err != nil {
				return err
			}

			ctrl.mu.Lock()
			ctrl.backupRunning = false
			ctrl.mu.Unlock()

		case <-ctrl.backupTriggerCh:
			// A cron goroutine requested a backup. Handle it from the event loop.
			ctrl.startBackupGoroutine(ctx, r, logger)

		case <-r.EventCh():
			if err := ctrl.reconcile(ctx, r, logger); err != nil {
				return err
			}

			r.ResetRestartBackoff()
		}
	}
}

// reconcile is called on every COSI event.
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

	return ctrl.reconcileCron(logger, backupCfg)
}

// handleManualTrigger checks the EtcdBackupRequest singleton and starts a backup
// goroutine if the manual flag is set, then clears the flag.
func (ctrl *EtcdBackupController) handleManualTrigger(ctx context.Context, r controller.Runtime, logger *zap.Logger, _ machineconfig.EtcdBackupConfig) error {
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

	// Clear the flag before starting to avoid double-firing.
	if err := safe.WriterModify(ctx, r, runtimeresource.NewEtcdBackupRequest(), func(req *runtimeresource.EtcdBackupRequest) error {
		req.TypedSpec().Manual = false

		return nil
	}); err != nil {
		return fmt.Errorf("error clearing backup request: %w", err)
	}

	// Called from the event loop — safe to call startBackupGoroutine directly.
	ctrl.startBackupGoroutine(ctx, r, logger)

	return nil
}

// reconcileCron synchronizes the cron scheduler with the current schedule string.
//
// stopCron releases mu before blocking on cronJob.Stop() to avoid deadlocking with
// cron goroutines that need mu to signal backupRunning.
func (ctrl *EtcdBackupController) reconcileCron(logger *zap.Logger, backupCfg machineconfig.EtcdBackupConfig) error {
	ctrl.mu.Lock()
	same := ctrl.currentSchedule == backupCfg.Schedule() && ctrl.cronJob != nil
	ctrl.mu.Unlock()

	if same {
		return nil
	}

	ctrl.stopCron()

	ctrl.mu.Lock()
	ctrl.currentSchedule = backupCfg.Schedule()
	ctrl.mu.Unlock()

	logger.Info("starting etcd backup cron", zap.String("schedule", ctrl.currentSchedule))

	c := cron.New(
		cron.WithLogger(cron.VerbosePrintfLogger(zap.NewStdLog(logger))),
		cron.WithChain(cron.SkipIfStillRunning(cron.VerbosePrintfLogger(zap.NewStdLog(logger)))),
	)

	triggerCh := ctrl.backupTriggerCh

	if _, err := c.AddFunc(ctrl.currentSchedule, func() {
		// Cron goroutine: never touches r. Signal the event loop instead.
		select {
		case triggerCh <- struct{}{}:
		default:
			// A trigger is already pending; skip this tick.
		}
	}); err != nil {
		return fmt.Errorf("invalid backup schedule %q: %w", ctrl.currentSchedule, err)
	}

	c.Start()

	ctrl.mu.Lock()
	ctrl.cronJob = c
	ctrl.mu.Unlock()

	return nil
}

// stopCron stops the cron scheduler and waits for any running cron goroutine to finish.
// It releases mu before blocking so that cron goroutines can still acquire it.
func (ctrl *EtcdBackupController) stopCron() {
	ctrl.mu.Lock()
	c := ctrl.cronJob
	ctrl.cronJob = nil
	ctrl.currentSchedule = ""
	ctrl.mu.Unlock()

	if c != nil {
		stopCtx := c.Stop()
		<-stopCtx.Done()
	}
}

// startBackupGoroutine must be called from the event loop.
// It reads r, writes the Running status via r, then launches the upload goroutine.
// The upload goroutine never touches r; it sends its result to backupResultCh.
func (ctrl *EtcdBackupController) startBackupGoroutine(ctx context.Context, r controller.Runtime, logger *zap.Logger) {
	ctrl.mu.Lock()
	if ctrl.backupRunning {
		ctrl.mu.Unlock()
		logger.Info("etcd backup: skipping, a backup is already running")

		return
	}

	ctrl.backupRunning = true
	ctrl.mu.Unlock()

	meta, ok := ctrl.readBackupMeta(ctx, r, logger)
	if !ok {
		ctrl.mu.Lock()
		ctrl.backupRunning = false
		ctrl.mu.Unlock()

		return
	}

	if err := safe.WriterModify(ctx, r, runtimeresource.NewEtcdBackupStatus(meta.statusID), func(res *runtimeresource.EtcdBackupStatus) error {
		res.TypedSpec().Node = meta.nodePart
		res.TypedSpec().StartedAt = meta.startedAt
		res.TypedSpec().S3Key = meta.s3Key
		res.TypedSpec().MemberID = meta.memberID
		res.TypedSpec().Phase = runtimeresource.EtcdBackupPhaseRunning

		return nil
	}); err != nil {
		ctrl.mu.Lock()
		ctrl.backupRunning = false
		ctrl.mu.Unlock()
		logger.Error("etcd backup: cannot write running status", zap.Error(err))

		return
	}

	resultCh := ctrl.backupResultCh

	go func() {
		sizeBytes, uploadErr := uploadSnapshot(ctx, meta.cfg, meta.dest, meta.s3Key)

		res := backupResult{
			statusID:    meta.statusID,
			startedAt:   meta.startedAt,
			completedAt: time.Now().UTC(),
		}

		if uploadErr != nil {
			res.phase = runtimeresource.EtcdBackupPhaseFailed
			res.errMsg = uploadErr.Error()
		} else {
			res.phase = runtimeresource.EtcdBackupPhaseSucceeded
			res.sizeBytes = sizeBytes
		}

		// Pruning does not touch r — it uses its own S3 client.
		if uploadErr == nil {
			pruneOldBackups(ctx, meta.cfg, meta.dest, meta.nodePart, logger)
		}

		resultCh <- res
	}()
}

// readBackupMeta reads the current machine config and etcd membership, builds the S3 key.
// Must be called from the event loop (uses r).
// Returns ok=false when the backup should be skipped.
func (ctrl *EtcdBackupController) readBackupMeta(ctx context.Context, r controller.Runtime, logger *zap.Logger) (backupMeta, bool) {
	var meta backupMeta

	machineConfig, err := safe.ReaderGetByID[*configresource.MachineConfig](ctx, r, configresource.ActiveID)
	if err != nil {
		logger.Error("etcd backup: cannot read machine config", zap.Error(err))

		return meta, false
	}

	meta.cfg = machineConfig.Config().EtcdBackupConfig()
	if meta.cfg == nil {
		return meta, false
	}

	membership, err := safe.ReaderGetByID[*etcdresource.MembershipStatus](ctx, r, etcdresource.MembershipStatusID)
	if err != nil {
		logger.Warn("etcd backup skipped: cannot read etcd membership status", zap.Error(err))

		return meta, false
	}

	if membership.TypedSpec().Phase != etcdresource.MembershipPhaseMember {
		logger.Warn("etcd backup skipped: member not ready",
			zap.String("phase", membership.TypedSpec().Phase.String()))

		return meta, false
	}

	meta.memberID = membership.TypedSpec().MemberID
	meta.startedAt = time.Now().UTC()
	meta.dest = meta.cfg.Destination()

	// Node name falls back to "node-<memberID>" until a dedicated hostname resource is available.
	meta.nodePart = "node"
	if meta.memberID != "" {
		meta.nodePart = "node-" + meta.memberID
	}

	keyTimestamp := formatKeyTimestamp(meta.startedAt)
	meta.s3Key = buildS3Key(meta.dest.Prefix(), meta.nodePart, meta.startedAt, keyTimestamp, meta.memberID)
	meta.statusID = meta.nodePart + "." + keyTimestamp

	return meta, true
}

// applyResult writes the final status of a completed backup.
// Called from the event loop so it may safely use r.
func (ctrl *EtcdBackupController) applyResult(ctx context.Context, r controller.Runtime, logger *zap.Logger, res backupResult) error {
	if err := safe.WriterModify(ctx, r, runtimeresource.NewEtcdBackupStatus(res.statusID), func(status *runtimeresource.EtcdBackupStatus) error {
		status.TypedSpec().CompletedAt = res.completedAt
		status.TypedSpec().Phase = res.phase
		status.TypedSpec().Error = res.errMsg
		status.TypedSpec().SizeBytes = res.sizeBytes

		return nil
	}); err != nil {
		return fmt.Errorf("applyResult: %w", err)
	}

	if res.phase == runtimeresource.EtcdBackupPhaseSucceeded {
		logger.Info("etcd backup completed",
			zap.String("statusID", res.statusID),
			zap.Int64("sizeBytes", res.sizeBytes),
			zap.Duration("duration", res.completedAt.Sub(res.startedAt)),
		)
	} else {
		logger.Error("etcd backup failed",
			zap.String("statusID", res.statusID),
			zap.String("error", res.errMsg),
		)
	}

	return nil
}

// uploadSnapshot streams an etcd snapshot directly to S3 and returns the number of bytes uploaded.
// It is called from a goroutine and must not touch controller.Runtime.
func uploadSnapshot(ctx context.Context, cfg machineconfig.EtcdBackupConfig, dest machineconfig.EtcdBackupDestination, s3Key string) (int64, error) {
	awsCfg, err := buildAWSConfig(ctx, cfg)
	if err != nil {
		return 0, fmt.Errorf("cannot build AWS config: %s", sanitizeError(err))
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

// pruneOldBackups removes old snapshots from S3, keeping the most recent retention.count objects.
// It is called from a goroutine and must not touch controller.Runtime.
func pruneOldBackups(ctx context.Context, cfg machineconfig.EtcdBackupConfig, dest machineconfig.EtcdBackupDestination, nodePart string, logger *zap.Logger) {
	awsCfg, err := buildAWSConfig(ctx, cfg)
	if err != nil {
		logger.Warn("etcd backup: cannot build S3 client for pruning", zap.Error(err))

		return
	}

	s3Client := buildS3ClientFromConfig(awsCfg, dest)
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
	// Member IDs are hex strings and cannot contain hyphens, so the last hyphen
	// in the filename is always the separator between timestamp and member ID.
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
	// Member IDs are hex strings (no hyphens), so the last hyphen separates timestamp from ID.
	if idx := strings.LastIndex(filename, "-"); idx > 0 {
		return filename[:idx]
	}

	return filename
}

// sanitizeError strips any URL from an error string to avoid leaking credentials
// that might appear in S3 endpoint URLs. It also handles URLs quoted with double-quotes
// as the AWS SDK v2 sometimes emits.
func sanitizeError(err error) string {
	msg := err.Error()

	for _, scheme := range []string{"https://", "http://"} {
		for {
			idx := strings.Index(msg, scheme)
			if idx < 0 {
				break
			}

			end := -1

			for _, term := range []byte{0x20, 0x22, 0x27} {
				if i := strings.IndexByte(msg[idx:], term); i >= 0 && (end < 0 || i < end) {
					end = i
				}
			}

			if end >= 0 {
				msg = msg[:idx] + "<endpoint>" + msg[idx+end:]
			} else {
				msg = msg[:idx] + "<endpoint>"

				break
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

	// io.EOF must be returned unwrapped — io.Reader contract.
	return n, err //nolint:wrapcheck
}
