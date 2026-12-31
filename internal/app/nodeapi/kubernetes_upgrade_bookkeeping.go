// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package nodeapi

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"time"

	"go.uber.org/zap"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// bookkeepingAttemptTimeout bounds one attempt to read or write the state of Kubernetes upgrades
// through one API server, so that a second attempt still fits in the time of a request.
const bookkeepingAttemptTimeout = 10 * time.Second

// bookkeeper reads and writes the state of Kubernetes upgrades in kube-system: the Lease, the
// ConfigMaps and the Events. It asks kube-apiserver on this node first and the cluster endpoint
// when that does not answer, so that kubectl get works while the endpoint is down, and the run
// can write its progress while the upgrade restarts kube-apiserver on this node.
type bookkeeper struct {
	sources []kubeSource
	logger  *zap.Logger

	mu      sync.Mutex
	clients []kubernetes.Interface
}

// kubeSource is one way to reach the cluster API.
type kubeSource struct {
	name   string
	client func(context.Context) (kubernetes.Interface, error)
}

func (s *Server) bookkeeper() *bookkeeper {
	return &bookkeeper{
		sources: []kubeSource{
			{name: "kube-apiserver on this node", client: s.kubeClient},
			{name: "the cluster endpoint", client: s.clusterKube},
		},
		logger: s.logger,
	}
}

// do calls fn with a client of each source in turn until one gives an answer: a success, or an
// error that another API server would return as well, such as NotFound or Conflict.
func (b *bookkeeper) do(ctx context.Context, fn func(context.Context, kubernetes.Interface) error) error {
	var err error

	for i, source := range b.sources {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return errors.Join(err, ctxErr)
		}

		err = b.attempt(ctx, i, fn)
		if err == nil || !answersElsewhere(err) {
			return err
		}

		if i+1 < len(b.sources) {
			b.logger.Debug("the cluster API did not answer; trying the next way to reach it",
				zap.String("tried", source.name), zap.String("next", b.sources[i+1].name), zap.Error(err))
		}
	}

	return err
}

func (b *bookkeeper) attempt(ctx context.Context, i int, fn func(context.Context, kubernetes.Interface) error) error {
	ctx, cancel := context.WithTimeout(ctx, bookkeepingAttemptTimeout)
	defer cancel()

	kube, err := b.client(ctx, i)
	if err != nil {
		return err
	}

	return fn(ctx, kube)
}

// client returns the client of source i, creating it once.
func (b *bookkeeper) client(ctx context.Context, i int) (kubernetes.Interface, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.clients == nil {
		b.clients = make([]kubernetes.Interface, len(b.sources))
	}

	if b.clients[i] != nil {
		return b.clients[i], nil
	}

	kube, err := b.sources[i].client(ctx)
	if err != nil {
		return nil, err
	}

	b.clients[i] = kube

	return kube, nil
}

// answered is an error that an API server gave as its answer, such as a refusal that the
// bookkeeping decided on what it read, rather than a request that did not reach the server.
// Another API server of the same cluster gives the same answer, so it is not asked.
type answered struct{ error }

func (a answered) Unwrap() error { return a.error }

// answersElsewhere reports whether another API server might answer where this one failed: the
// request did not reach it, or it was unavailable or overloaded. errUnavailable wraps a failed
// read in the same status, so such reads are tried again too.
func answersElsewhere(err error) bool {
	var answer answered
	if errors.Is(err, errLeaseLost) || errors.Is(err, errNotRunning) || errors.As(err, &answer) {
		return false
	}

	var status apierrors.APIStatus
	if !errors.As(err, &status) {
		return true
	}

	return apierrors.IsServiceUnavailable(err) || apierrors.IsTimeout(err) || apierrors.IsServerTimeout(err) ||
		apierrors.IsInternalError(err) || apierrors.IsTooManyRequests(err) || apierrors.IsUnexpectedServerError(err)
}

// Reasons of the Events of a Kubernetes upgrade.
const (
	// eventAction is the action the Events report, which kube-apiserver requires of an Event
	// with an event time.
	eventAction = "UpgradeKubernetes"
	// maxEventMessage is the longest message kube-apiserver accepts in an Event.
	maxEventMessage = 1024

	eventReasonRunning   = "KubernetesUpgradeRunning"
	eventReasonSucceeded = "KubernetesUpgradeSucceeded"
	eventReasonFailed    = "KubernetesUpgradeFailed"
)

// newUpgradeEvent is the Event that says an upgrade changed its phase, so that alerts on Events
// in kube-system see a Kubernetes upgrade start and end. The event time is set: kube-apiserver
// accepts an Event about a cluster-wide object in kube-system only in that form, which also
// needs the action and the reporting controller and instance.
func newUpgradeEvent(ku *KubernetesUpgrade, reason, message string, now time.Time) *corev1.Event {
	if len(message) > maxEventMessage {
		message = message[:maxEventMessage]
	}

	eventType := corev1.EventTypeNormal
	if reason == eventReasonFailed {
		eventType = corev1.EventTypeWarning
	}

	at := metav1.NewTime(now)
	node := ku.Labels[NodeLabel]

	return &corev1.Event{
		ObjectMeta: metav1.ObjectMeta{
			Name:      ku.Name + "." + strconv.FormatInt(now.UnixNano(), 16),
			Namespace: ServiceNamespace,
			Labels:    map[string]string{labelManagedBy: fieldManager, labelKubernetesUpgrade: ku.Name},
		},
		InvolvedObject: corev1.ObjectReference{
			APIVersion: GroupVersion,
			Kind:       "KubernetesUpgrade",
			Name:       ku.Name,
			UID:        ku.UID,
		},
		Action:              eventAction,
		Reason:              reason,
		Message:             message,
		Type:                eventType,
		Source:              corev1.EventSource{Component: fieldManager, Host: node},
		ReportingController: Group + "/nodeapi",
		ReportingInstance:   node,
		EventTime:           metav1.NewMicroTime(now),
		FirstTimestamp:      at,
		LastTimestamp:       at,
		Count:               1,
	}
}

func createEvent(ctx context.Context, kube kubernetes.Interface, event *corev1.Event) error {
	if _, err := kube.CoreV1().Events(ServiceNamespace).Create(ctx, event, metav1.CreateOptions{FieldManager: fieldManager}); err != nil {
		return fmt.Errorf("creating Event %s/%s: %w", ServiceNamespace, event.Name, err)
	}

	return nil
}
