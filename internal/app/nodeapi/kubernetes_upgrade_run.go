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

// The end of a run writes the result and then releases the Lease, each within its own time, so
// that a failed write still leaves time to release the Lease.
const (
	// retryInterval is the pause between attempts to write the record or the Lease at the end of
	// a run.
	retryInterval = 2 * time.Second
	// stopWriteTimeout and stopReleaseTimeout replace them when nodeapi stops, so that both fit
	// in runStopTimeout.
	stopWriteTimeout   = 12 * time.Second
	stopReleaseTimeout = 8 * time.Second
	// eventTimeout bounds writing an Event.
	eventTimeout = 10 * time.Second
)

// finalWriteTimeout and releaseTimeout bound the writes at the end of a run, which retry while
// kube-apiserver restarts. Tests shorten them.
var (
	finalWriteTimeout = 2 * time.Minute
	releaseTimeout    = time.Minute
)

// errNodeAPIStopped ends the runs of a nodeapi that stops.
var errNodeAPIStopped = errors.New("nodeapi stopped during the upgrade; create a new KubernetesUpgrade to continue")

// canceledError ends a run whose KubernetesUpgrade a user deleted.
type canceledError struct {
	user string
}

func (e canceledError) Error() string {
	return "canceled by " + e.user
}

// errRunTimedOut ends a run that took longer than spec.timeout.
func errRunTimedOut(timeout time.Duration) error {
	return fmt.Errorf("the upgrade did not finish within %s; create a new KubernetesUpgrade to continue: "+
		"it detects the lowest version the cluster runs and goes on from there", timeout)
}

// kubernetesUpgradeRun is one Kubernetes upgrade running in the background. It is the log writer
// of the upgrade: every line goes to the log of nodeapi and into the record, which is written to
// the ConfigMap of the upgrade on every change of phase and every few seconds in between.
type kubernetesUpgradeRun struct {
	books  *bookkeeper
	logger *zap.Logger
	timing leaseTiming

	// ctx ends the run; cancel ends it with a cause: the deadline, a cancel request, a lost
	// lock or the stop of nodeapi.
	ctx    context.Context //nolint:containedctx // the run outlives the request that started it
	cancel context.CancelCauseFunc

	// acquired is when the run took the Lease.
	acquired time.Time
	// fenced runs stop when their Lease could expire before they notice. A run on the only
	// control plane node is not fenced: no other node could take the Lease, and the renewals
	// fail for as long as the upgrade restarts kube-apiserver on this node.
	fenced bool

	mu     sync.Mutex
	record record
	dirty  bool

	// writeMu keeps two writes of the record from racing each other.
	writeMu sync.Mutex
}

// Write implements io.Writer for the log of the upgrade. pkg/cluster/kubernetes writes each log
// line with one call and without a newline.
func (r *kubernetesUpgradeRun) Write(p []byte) (int, error) {
	lines := logLines(p)
	if len(lines) == 0 {
		return len(p), nil
	}

	r.mu.Lock()
	r.record.log = appendLog(r.record.log, lines...)
	r.record.upgrade.Status.LogLines += len(lines)
	r.record.upgrade.Status.CurrentStep = strings.TrimSpace(lines[len(lines)-1])
	r.dirty = true
	r.mu.Unlock()

	for _, line := range lines {
		r.logger.Info(line)
	}

	return len(p), nil
}

// execute runs the upgrade until it ends or the context of the run ends. It holds the Lease
// while it runs, writes the result and releases the Lease before it returns.
func (r *kubernetesUpgradeRun) execute(upgrader kubernetesUpgrader, options k8sup.UpgradeOptions) {
	defer func() {
		if err := upgrader.Close(); err != nil {
			r.logger.Debug("closing the clients of the Kubernetes upgrade", zap.Error(err))
		}
	}()

	defer r.cancel(nil)

	ctx, stopWorkers := context.WithCancel(r.ctx)

	var wg sync.WaitGroup

	wg.Go(func() { r.keepLease(ctx) })
	wg.Go(func() { r.flush(ctx) })

	r.setPhase(PhaseRunning, "")
	r.save(ctx)
	r.emit(eventReasonRunning, r.message())

	err := upgrader.Upgrade(r.ctx, options)

	stopWorkers()
	wg.Wait()

	err = withCause(err, context.Cause(r.ctx))

	r.finish(err)
	r.end(errors.Is(err, errNodeAPIStopped))
}

// withCause names why the run ended when it ended through its context, in place of the bare
// context error the upgrade returned.
func withCause(err, cause error) error {
	switch {
	case err == nil || cause == nil || errors.Is(err, cause):
		return err
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return cause
	default:
		return fmt.Errorf("%w: %w", cause, err)
	}
}

// end writes the result and releases the Lease. When the result cannot be written into the
// ConfigMap, the Lease keeps it, so that readers still report it.
func (r *kubernetesUpgradeRun) end(stopping bool) {
	writeTimeout, releaseIn := finalWriteTimeout, releaseTimeout
	if stopping {
		writeTimeout, releaseIn = stopWriteTimeout, stopReleaseTimeout
	}

	writeCtx, cancelWrite := context.WithTimeout(context.Background(), writeTimeout)
	writeErr := r.retry(writeCtx, r.write)

	cancelWrite()

	var kept *leaseResult

	if writeErr != nil {
		phase, message := r.result()
		kept = &leaseResult{phase: phase, message: message}

		r.logger.Error("the result of the Kubernetes upgrade could not be written into its ConfigMap; keeping it on the Lease",
			zap.String("phase", phase), zap.String("message", message), zap.Error(writeErr))
	}

	releaseCtx, cancelRelease := context.WithTimeout(context.Background(), releaseIn)
	defer cancelRelease()

	if err := r.retry(releaseCtx, func(ctx context.Context) error { return r.release(ctx, kept) }); err != nil {
		r.logger.Error("releasing the lock of the Kubernetes upgrade failed; it expires on its own", zap.Error(err))
	}

	phase, message := r.result()
	if phase == PhaseSucceeded {
		r.emit(eventReasonSucceeded, message)
	} else {
		r.emit(eventReasonFailed, message)
	}
}

// keepLease renews the Lease until ctx ends. It stops the run when a user asked to cancel it,
// when the Lease was lost, and when no renewal succeeded for so long that the Lease might
// expire soon: then another control plane could take it while this run still changes the
// cluster.
func (r *kubernetesUpgradeRun) keepLease(ctx context.Context) {
	ticker := time.NewTicker(r.timing.renewInterval)
	defer ticker.Stop()

	fence := newLeaseFence(r.fenced, r.acquired, r.timing.duration-r.timing.margin)
	defer fence.stop()

	var lastErr error

	for {
		select {
		case <-ctx.Done():
			return
		case <-fence.expired():
			err := fmt.Errorf("the lock could not be renewed for %s, so the upgrade stopped before another control plane could take the lock", fence.after)
			if lastErr != nil {
				err = fmt.Errorf("%w: %w", err, lastErr)
			}

			r.logger.Error("stopping the Kubernetes upgrade", zap.Error(err))
			r.cancel(err)

			return
		case <-ticker.C:
		}

		sent := time.Now()

		var canceledBy string

		err := r.books.do(ctx, func(ctx context.Context, kube kubernetes.Interface) error {
			var renewErr error

			canceledBy, renewErr = renewLease(ctx, kube, r.name(), sent)

			return renewErr
		})

		switch {
		case err == nil && canceledBy != "":
			r.logger.Info("stopping the Kubernetes upgrade on request", zap.String("user", canceledBy))
			r.cancel(canceledError{user: canceledBy})

			return
		case err == nil:
			fence.renewed(sent)
		case errors.Is(err, errLeaseLost):
			r.logger.Error("stopping the Kubernetes upgrade", zap.Error(err))
			r.cancel(err)

			return
		case ctx.Err() == nil:
			lastErr = err

			r.logger.Warn("renewing the lock of the Kubernetes upgrade failed; trying again", zap.Error(err))
		}
	}
}

// leaseFence fires when the Lease of a run was not renewed for after, measured from the time the
// last successful renewal was sent. A fence that is not enabled never fires.
type leaseFence struct {
	after time.Duration
	timer *time.Timer
}

func newLeaseFence(enabled bool, acquired time.Time, after time.Duration) *leaseFence {
	f := &leaseFence{after: after}
	if enabled {
		f.timer = time.NewTimer(time.Until(acquired.Add(after)))
	}

	return f
}

// expired returns the channel the fence fires on; a nil channel, which never delivers, when the
// fence is not enabled.
func (f *leaseFence) expired() <-chan time.Time {
	if f.timer == nil {
		return nil
	}

	return f.timer.C
}

// renewed moves the fence after a renewal sent at the given time succeeded.
func (f *leaseFence) renewed(sent time.Time) {
	if f.timer != nil {
		f.timer.Reset(time.Until(sent.Add(f.after)))
	}
}

func (f *leaseFence) stop() {
	if f.timer != nil {
		f.timer.Stop()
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
// upgrade, and returns the last error.
func (r *kubernetesUpgradeRun) retry(ctx context.Context, fn func(context.Context) error) error {
	for {
		err := fn(ctx)
		if err == nil {
			return nil
		}

		select {
		case <-ctx.Done():
			return err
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

	err := r.books.do(ctx, func(ctx context.Context, kube kubernetes.Interface) error {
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

func (r *kubernetesUpgradeRun) release(ctx context.Context, result *leaseResult) error {
	return r.books.do(ctx, func(ctx context.Context, kube kubernetes.Interface) error {
		return releaseLease(ctx, kube, r.name(), result)
	})
}

// emit writes an Event about the upgrade; an Event that cannot be written is only logged.
func (r *kubernetesUpgradeRun) emit(reason, message string) {
	r.mu.Lock()
	upgrade := r.record.upgrade
	r.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), eventTimeout)
	defer cancel()

	event := newUpgradeEvent(&upgrade, reason, message, time.Now())

	if err := r.books.do(ctx, func(ctx context.Context, kube kubernetes.Interface) error { return createEvent(ctx, kube, event) }); err != nil {
		r.logger.Warn("writing an Event about the Kubernetes upgrade failed", zap.String("reason", reason), zap.Error(err))
	}
}

func (r *kubernetesUpgradeRun) name() string {
	r.mu.Lock()
	defer r.mu.Unlock()

	return r.record.upgrade.Name
}

func (r *kubernetesUpgradeRun) message() string {
	r.mu.Lock()
	defer r.mu.Unlock()

	return r.record.upgrade.Status.Message
}

func (r *kubernetesUpgradeRun) result() (phase, message string) {
	r.mu.Lock()
	defer r.mu.Unlock()

	return r.record.upgrade.Status.Phase, r.record.upgrade.Status.Message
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

	var canceled canceledError

	switch {
	case err == nil:
		r.logger.Info("Kubernetes upgrade succeeded")
	case errors.As(err, &canceled):
		phase = PhaseFailed
		message = fmt.Sprintf("the upgrade from Kubernetes %s to %s was %s; the steps done before stay done, "+
			"and the log subresource shows them; create a new KubernetesUpgrade to continue", status.FromVersion, status.ToVersion, canceled)

		r.logger.Warn("Kubernetes upgrade canceled", zap.String("user", canceled.user))
	default:
		phase = PhaseFailed
		message = fmt.Sprintf("the upgrade from Kubernetes %s to %s failed: %s; read the log subresource for the steps before the failure",
			status.FromVersion, status.ToVersion, err)

		r.logger.Error("Kubernetes upgrade failed", zap.Error(err))
	}

	r.setPhase(phase, message)

	r.mu.Lock()
	r.record.upgrade.Status.FinishTime = &finished
	r.mu.Unlock()
}

// lineLog keeps the last lines a dry run logged, without diffs, in a ring of fixed size, so that
// a dry run that logs much does not grow the memory of nodeapi.
type lineLog struct {
	mu sync.Mutex
	// ring holds up to cap lines; next is where the next line goes once it is full.
	ring []string
	next int
	size int
}

func newLineLog(size int) *lineLog {
	return &lineLog{ring: make([]string, 0, size), size: size}
}

// Write implements io.Writer.
func (l *lineLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	for _, line := range logLines(p) {
		if len(l.ring) < l.size {
			l.ring = append(l.ring, line)

			continue
		}

		l.ring[l.next] = line
		l.next = (l.next + 1) % l.size
	}

	return len(p), nil
}

// lines returns the kept lines, oldest first.
func (l *lineLog) lines() []string {
	l.mu.Lock()
	defer l.mu.Unlock()

	return slices.Concat(l.ring[l.next:], l.ring[:l.next])
}

// splitLogLines splits what one log call wrote into lines.
func splitLogLines(p []byte) []string {
	text := strings.TrimRight(string(p), "\n")
	if strings.TrimSpace(text) == "" {
		return nil
	}

	return strings.Split(text, "\n")
}

// logLines splits what one log call of an upgrade wrote into lines, with the diffs of manifests
// taken out. pkg/cluster/kubernetes logs the whole diff of every object the manifest sync
// creates, changes or deletes, and a diff of a Secret holds its data, such as a bootstrap token.
// The log is kept in a ConfigMap that every reader of node.heimdallos.dev may read, so no diff is
// kept: the line before each diff already names the action and the object, which is what the
// status needs.
//
// A diff is written with one call, and every diff starts as the text differ of the manifests
// writes it: with the "--- " and "+++ " file lines, or with "@@ " when it is too large to show.
func logLines(p []byte) []string {
	if isManifestDiff(string(p)) {
		return []string{diffOmitted}
	}

	return splitLogLines(p)
}

// diffOmitted stands for a diff in the log.
const diffOmitted = "   (diff omitted: the node API does not keep diffs of manifests, which may hold Secret data)"

func isManifestDiff(text string) bool {
	return (strings.HasPrefix(text, "--- ") && strings.Contains(text, "\n+++ ")) || strings.HasPrefix(text, "@@ ")
}
