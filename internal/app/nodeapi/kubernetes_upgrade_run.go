// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package nodeapi

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"go.uber.org/zap"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	k8sup "github.com/siderolabs/talos/pkg/cluster/kubernetes"
)

// retryInterval is the pause between attempts to write the record or the Lease at the end of
// a run.
const retryInterval = 2 * time.Second

// kubernetesUpgradeRun is one Kubernetes upgrade running in the background. It is the log writer
// of the upgrade: every line goes to the log of nodeapi and into the record, which is written to
// the ConfigMap of the upgrade on every change of phase and every few seconds in between.
type kubernetesUpgradeRun struct {
	kube   func(context.Context) (kubernetes.Interface, error)
	logger *zap.Logger

	mu     sync.Mutex
	record record
	dirty  bool
	client kubernetes.Interface

	// writeMu keeps two writes of the record from racing each other.
	writeMu sync.Mutex
}

// Write implements io.Writer for the log of the upgrade. pkg/cluster/kubernetes writes each log
// line with one call and without a newline.
func (r *kubernetesUpgradeRun) Write(p []byte) (int, error) {
	lines := splitLogLines(p)
	if len(lines) == 0 {
		return len(p), nil
	}

	r.mu.Lock()
	r.record.log = appendLog(r.record.log, lines...)
	r.record.upgrade.Status.CurrentStep = strings.TrimSpace(lines[len(lines)-1])
	r.dirty = true
	r.mu.Unlock()

	for _, line := range lines {
		r.logger.Info(line)
	}

	return len(p), nil
}

// execute runs the upgrade with its own context, so that it goes on after the request returns,
// bounded by kubernetesUpgradeRunTime. It holds the Lease while it runs and writes the result.
func (r *kubernetesUpgradeRun) execute(upgrader kubernetesUpgrader, options k8sup.UpgradeOptions) {
	defer func() {
		if err := upgrader.Close(); err != nil {
			r.logger.Debug("closing the clients of the Kubernetes upgrade", zap.Error(err))
		}
	}()

	ctx, cancel := context.WithTimeoutCause(context.Background(), kubernetesUpgradeRunTime,
		fmt.Errorf("the upgrade did not finish within %s", kubernetesUpgradeRunTime))
	defer cancel()

	ctx, stop := context.WithCancelCause(ctx)

	var wg sync.WaitGroup

	wg.Go(func() { r.keepLease(ctx, stop) })
	wg.Go(func() { r.flush(ctx) })

	r.setPhase(PhaseRunning, "")
	r.save(ctx)

	err := upgrader.Upgrade(ctx, options)
	if cause := context.Cause(ctx); err != nil && cause != nil && !errors.Is(err, cause) {
		err = fmt.Errorf("%w: %w", cause, err)
	}

	stop(nil)
	wg.Wait()

	r.finish(err)

	finalCtx, finalCancel := context.WithTimeout(context.Background(), finalWriteTimeout)
	defer finalCancel()

	r.retry(finalCtx, "writing the result of the Kubernetes upgrade", r.write)
	r.retry(finalCtx, "releasing the lock of the Kubernetes upgrade", r.release)
}

// keepLease renews the Lease until ctx ends, and stops the run when another upgrade took it.
func (r *kubernetesUpgradeRun) keepLease(ctx context.Context, stop context.CancelCauseFunc) {
	ticker := time.NewTicker(leaseRenewInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}

		err := r.withClient(ctx, func(ctx context.Context, kube kubernetes.Interface) error {
			return renewLease(ctx, kube, r.name(), time.Now())
		})

		switch {
		case errors.Is(err, errLeaseLost):
			r.logger.Warn("stopping the Kubernetes upgrade", zap.Error(err))
			stop(errLeaseLost)

			return
		case err != nil && ctx.Err() == nil:
			r.logger.Warn("renewing the lock of the Kubernetes upgrade failed; trying again", zap.Error(err))
		}
	}
}

// flush writes new log lines into the record every recordFlushInterval.
func (r *kubernetesUpgradeRun) flush(ctx context.Context) {
	ticker := time.NewTicker(recordFlushInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}

		r.mu.Lock()
		dirty := r.dirty
		r.mu.Unlock()

		if dirty {
			r.save(ctx)
		}
	}
}

// save writes the record once and logs a failure: the next write carries the same lines.
func (r *kubernetesUpgradeRun) save(ctx context.Context) {
	if err := r.write(ctx); err != nil && ctx.Err() == nil {
		r.logger.Warn("writing the status of the Kubernetes upgrade failed; trying again later", zap.Error(err))
	}
}

// retry calls fn until it succeeds or ctx ends, as kube-apiserver may restart at the end of an
// upgrade.
func (r *kubernetesUpgradeRun) retry(ctx context.Context, what string, fn func(context.Context) error) {
	for {
		err := fn(ctx)
		if err == nil {
			return
		}

		select {
		case <-ctx.Done():
			r.logger.Error(what+" failed", zap.Error(err))

			return
		case <-time.After(retryInterval):
		}
	}
}

// write writes a snapshot of the record into its ConfigMap.
func (r *kubernetesUpgradeRun) write(ctx context.Context) error {
	r.writeMu.Lock()
	defer r.writeMu.Unlock()

	r.mu.Lock()
	snapshot := r.record
	snapshot.log = slices.Clone(r.record.log)
	r.dirty = false
	r.mu.Unlock()

	err := r.withClient(ctx, func(ctx context.Context, kube kubernetes.Interface) error {
		return updateRecord(ctx, kube, &snapshot)
	})

	r.mu.Lock()
	defer r.mu.Unlock()

	if err != nil {
		r.dirty = true

		return err
	}

	r.record.resourceVersion = snapshot.resourceVersion

	return nil
}

func (r *kubernetesUpgradeRun) release(ctx context.Context) error {
	return r.withClient(ctx, func(ctx context.Context, kube kubernetes.Interface) error {
		return releaseLease(ctx, kube, r.name())
	})
}

// withClient calls fn with the cluster client, bounded by recordWriteTimeout. The client is
// created once and kept for the rest of the run.
func (r *kubernetesUpgradeRun) withClient(ctx context.Context, fn func(context.Context, kubernetes.Interface) error) error {
	ctx, cancel := context.WithTimeout(ctx, recordWriteTimeout)
	defer cancel()

	r.mu.Lock()
	kube := r.client
	r.mu.Unlock()

	if kube == nil {
		var err error

		if kube, err = r.kube(ctx); err != nil {
			return err
		}

		r.mu.Lock()
		r.client = kube
		r.mu.Unlock()
	}

	return fn(ctx, kube)
}

func (r *kubernetesUpgradeRun) name() string {
	r.mu.Lock()
	defer r.mu.Unlock()

	return r.record.upgrade.Name
}

func (r *kubernetesUpgradeRun) setPhase(phase, message string) {
	r.mu.Lock()
	defer r.mu.Unlock()

	status := &r.record.upgrade.Status
	status.Phase = phase

	if message != "" {
		status.Message = message
	}

	r.dirty = true
}

// finish records the result of the upgrade.
func (r *kubernetesUpgradeRun) finish(err error) {
	r.mu.Lock()
	status := r.record.upgrade.Status
	r.mu.Unlock()

	finished := metav1.NewTime(time.Now().UTC().Truncate(time.Second))

	phase, message := PhaseSucceeded, fmt.Sprintf("Kubernetes was upgraded from %s to %s", status.FromVersion, status.ToVersion)

	if err != nil {
		phase = PhaseFailed
		message = fmt.Sprintf("the upgrade from Kubernetes %s to %s failed: %s; read the log subresource for the steps before the failure",
			status.FromVersion, status.ToVersion, err)

		r.logger.Error("Kubernetes upgrade failed", zap.Error(err))
	} else {
		r.logger.Info("Kubernetes upgrade succeeded")
	}

	r.setPhase(phase, message)

	r.mu.Lock()
	r.record.upgrade.Status.FinishTime = &finished
	r.mu.Unlock()
}

// lineLog collects the log lines of a dry run.
type lineLog struct {
	mu    sync.Mutex
	lines []string
}

// Write implements io.Writer.
func (l *lineLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.lines = append(l.lines, splitLogLines(p)...)

	return len(p), nil
}

// tail returns the last n lines.
func (l *lineLog) tail(n int) []string {
	l.mu.Lock()
	defer l.mu.Unlock()

	if len(l.lines) > n {
		return slices.Clone(l.lines[len(l.lines)-n:])
	}

	return slices.Clone(l.lines)
}

// splitLogLines splits what one log call wrote into lines.
func splitLogLines(p []byte) []string {
	text := strings.TrimRight(string(p), "\n")
	if strings.TrimSpace(text) == "" {
		return nil
	}

	return strings.Split(text, "\n")
}
