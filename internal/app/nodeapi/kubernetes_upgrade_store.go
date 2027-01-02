// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package nodeapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"go.uber.org/zap"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/util/retry"
)

// A Kubernetes upgrade keeps its state in kube-system, so that every control plane node can
// answer for it and the state outlives a restart of nodeapi: a Lease lets one upgrade run at a
// time, and a ConfigMap per upgrade holds its spec, status and log.
const (
	// kubernetesUpgradeLease is the Lease an upgrade holds while it runs.
	kubernetesUpgradeLease = "heimdallos-kubernetes-upgrade"
	// kubernetesUpgradeRecordPrefix starts the name of the ConfigMap of an upgrade.
	kubernetesUpgradeRecordPrefix = kubernetesUpgradeLease + "-"
	// labelKubernetesUpgrade carries the name of the upgrade on its ConfigMap.
	labelKubernetesUpgrade = Group + "/kubernetes-upgrade"
	labelManagedBy         = "app.kubernetes.io/managed-by"

	// annotationCancel on the Lease names the upgrade a user asked to cancel, and
	// annotationCanceledBy the user. The run reads them when it renews the Lease.
	annotationCancel     = Group + "/cancel"
	annotationCanceledBy = Group + "/canceled-by"
	// annotationResultOf, annotationResultPhase and annotationResultMessage keep the result of
	// an upgrade on the Lease when its run could not write the result into its ConfigMap.
	annotationResultOf      = Group + "/result-of"
	annotationResultPhase   = Group + "/result-phase"
	annotationResultMessage = Group + "/result-message"

	// maxLogLines and maxLogBytes bound the log a ConfigMap keeps, well below the size limit
	// of an object; older lines are dropped first.
	maxLogLines = 1000
	maxLogBytes = 512 * 1024
	// maxRecords is how many upgrades kube-system keeps; the oldest finished ones are deleted
	// when a new upgrade starts.
	maxRecords = 20
	// maxResultMessage bounds a result kept in an annotation of the Lease.
	maxResultMessage = 4096

	recordKeySpec   = "spec"
	recordKeyStatus = "status"
	recordKeyLog    = "log"
)

// recordSelector selects the ConfigMaps of Kubernetes upgrades that nodeapi wrote.
var recordSelector = labelKubernetesUpgrade + "," + labelManagedBy + "=" + fieldManager

// leaseTiming is how the Lease of a run is kept.
type leaseTiming struct {
	// duration is how long the Lease stays valid without a renewal: longer than a restart of
	// kube-apiserver, during which the run cannot renew it.
	duration time.Duration
	// renewInterval is how often a run renews its Lease and looks for a cancel request.
	renewInterval time.Duration
	// margin is how long before the Lease could expire a run that cannot renew it stops, so
	// that it no longer changes the cluster when another control plane may take the Lease.
	margin time.Duration
}

var defaultLeaseTiming = leaseTiming{duration: 5 * time.Minute, renewInterval: 30 * time.Second, margin: time.Minute}

// errLeaseLost is returned when the Lease of a run was taken over, released or deleted.
var errLeaseLost = errors.New("the upgrade lost its lock")

// errNotRunning is returned by a cancel request for an upgrade that no longer holds the Lease.
var errNotRunning = errors.New("the upgrade no longer runs")

// leaseState is who holds the Lease, and whether the holder still renews it.
type leaseState struct {
	holder string
	active bool
	lease  *coordinationv1.Lease
}

// leaseObserver judges whether a Lease expired by the time of this node, as the leader election
// of client-go does: a Lease counts as expired only after this node saw it unchanged for its
// whole duration. The renew time a holder writes comes from the clock of another node, so
// comparing it with the clock of this node would let clock skew end a Lease that is renewed.
type leaseObserver struct {
	mu         sync.Mutex
	seen       string
	observedAt time.Time
}

// active reports whether the holder of lease still renews it at now.
func (o *leaseObserver) active(lease *coordinationv1.Lease, now time.Time) bool {
	if lease.Spec.HolderIdentity == nil || *lease.Spec.HolderIdentity == "" {
		return false
	}

	duration := defaultLeaseTiming.duration
	if lease.Spec.LeaseDurationSeconds != nil {
		duration = time.Duration(*lease.Spec.LeaseDurationSeconds) * time.Second
	}

	o.mu.Lock()
	defer o.mu.Unlock()

	if seen := leaseVersion(lease); seen != o.seen {
		o.seen = seen
		o.observedAt = now

		return true
	}

	return now.Sub(o.observedAt) < duration
}

// leaseVersion identifies what a holder wrote into the Lease; it changes with every renewal.
func leaseVersion(lease *coordinationv1.Lease) string {
	var holder, acquired, renewed string

	if lease.Spec.HolderIdentity != nil {
		holder = *lease.Spec.HolderIdentity
	}

	if lease.Spec.AcquireTime != nil {
		acquired = lease.Spec.AcquireTime.UTC().Format(time.RFC3339Nano)
	}

	if lease.Spec.RenewTime != nil {
		renewed = lease.Spec.RenewTime.UTC().Format(time.RFC3339Nano)
	}

	return holder + "|" + acquired + "|" + renewed
}

func readLease(ctx context.Context, kube kubernetes.Interface, observer *leaseObserver, now time.Time) (leaseState, error) {
	lease, err := kube.CoordinationV1().Leases(ServiceNamespace).Get(ctx, kubernetesUpgradeLease, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return leaseState{}, nil
	}

	if err != nil {
		return leaseState{}, errUnavailable("reading the Lease %s/%s of Kubernetes upgrades: %s", ServiceNamespace, kubernetesUpgradeLease, err)
	}

	state := leaseState{lease: lease}

	if lease.Spec.HolderIdentity != nil {
		state.holder = *lease.Spec.HolderIdentity
	}

	state.active = observer.active(lease, now)

	return state, nil
}

// errUpgradeRunning refuses an upgrade while another one holds the Lease.
func errUpgradeRunning(k *kind, name, holder string) error {
	return apierrors.NewConflict(groupResource(k), name, fmt.Errorf(
		"Kubernetes upgrade %s is running; only one runs at a time, so wait until kubectl get kubernetesupgrade %s shows Succeeded or Failed", holder, holder))
}

// leaseSettler writes what the Lease as it was before tells about upgrades that ended, before
// the Lease is taken and that is lost.
type leaseSettler func(ctx context.Context, kube kubernetes.Interface, previous leaseState) error

// acquireLease takes the Lease for the upgrade name, or refuses with a Conflict that names the
// upgrade which holds it. Before it takes a free Lease it calls settle, when it is not nil, with
// the Lease as it was: taking the Lease clears the result a run kept there and the name of the
// run whose Lease expired, and a reader that then finds the record of that run still Running
// could only report it as interrupted.
func acquireLease(ctx context.Context, kube kubernetes.Interface, observer *leaseObserver, k *kind, name string, now time.Time,
	timing leaseTiming, settle leaseSettler,
) error {
	state, err := readLease(ctx, kube, observer, now)
	if err != nil {
		return err
	}

	if state.active {
		return errUpgradeRunning(k, name, state.holder)
	}

	if state.lease == nil {
		if restoreErr := restoreDeletedLease(ctx, kube, observer, now, timing); restoreErr != nil {
			return restoreErr
		}
	}

	if settle != nil {
		if settleErr := settle(ctx, kube, state); settleErr != nil {
			return settleErr
		}
	}

	leases := kube.CoordinationV1().Leases(ServiceNamespace)

	if state.lease == nil {
		_, err = leases.Create(ctx, newLease(name, now, timing), metav1.CreateOptions{FieldManager: fieldManager})
	} else {
		lease := state.lease.DeepCopy()
		holdLease(lease, name, now, timing)

		// the resource version in the object makes the update fail if another node took the
		// Lease since it was read
		_, err = leases.Update(ctx, lease, metav1.UpdateOptions{FieldManager: fieldManager})
	}

	switch {
	case apierrors.IsAlreadyExists(err), apierrors.IsConflict(err):
		return apierrors.NewConflict(groupResource(k), name, errors.New(
			"another Kubernetes upgrade was created at the same moment and holds the lock; see kubectl get kubernetesupgrades"))
	case err != nil:
		return errUnavailable("taking the Lease %s/%s for Kubernetes upgrade %s: %s", ServiceNamespace, kubernetesUpgradeLease, name, err)
	}

	return nil
}

// restoreDeletedLease handles a Lease that is missing while an upgrade is in progress: someone
// deleted it, and the run of that upgrade may still change the cluster until it notices at its
// next renewal. Starting another upgrade at once could run two at a time, so the Lease is created
// again for the upgrade in progress and the request is refused. A run that still goes on keeps
// renewing the Lease; a run that ended leaves it to expire, and then the next request takes it.
func restoreDeletedLease(ctx context.Context, kube kubernetes.Interface, observer *leaseObserver, now time.Time, timing leaseTiming) error {
	holder, err := latestInProgress(ctx, kube)
	if err != nil {
		return errUnavailable("reading the Kubernetes upgrade records in namespace %s, to see whether one is in progress, failed: %s", ServiceNamespace, err)
	}

	if holder == "" {
		return nil
	}

	created, err := kube.CoordinationV1().Leases(ServiceNamespace).Create(ctx, newLease(holder, now, timing), metav1.CreateOptions{FieldManager: fieldManager})

	switch {
	case err == nil:
		// this node saw the Lease from the moment it created it, so it counts the wait from now
		observer.active(created, now)
	case !apierrors.IsAlreadyExists(err):
		return errUnavailable("the Lease %s/%s was deleted while Kubernetes upgrade %s was in progress, and creating it again failed: %s; send the request again",
			ServiceNamespace, kubernetesUpgradeLease, holder, err)
	}

	return answered{errUnavailable("the lock was deleted: the Lease %s/%s was missing while Kubernetes upgrade %s was in progress, so it was created again for %s, "+
		"which keeps it if its run still goes on; wait %s and send the request again", ServiceNamespace, kubernetesUpgradeLease, holder, holder, timing.duration)}
}

// latestInProgress returns the name of the upgrade in progress that started last, or an empty
// string when none is in progress.
func latestInProgress(ctx context.Context, kube kubernetes.Interface) (string, error) {
	records, err := listRecords(ctx, kube, zap.NewNop())
	if err != nil {
		return "", err
	}

	var latest *record

	for _, r := range records {
		if inProgress(r.upgrade.Status.Phase) && (latest == nil || startOf(r).After(startOf(latest))) {
			latest = r
		}
	}

	if latest == nil {
		return "", nil
	}

	return latest.upgrade.Name, nil
}

func newLease(name string, now time.Time, timing leaseTiming) *coordinationv1.Lease {
	lease := &coordinationv1.Lease{
		ObjectMeta: metav1.ObjectMeta{
			Name:      kubernetesUpgradeLease,
			Namespace: ServiceNamespace,
			Labels:    map[string]string{labelManagedBy: fieldManager},
		},
	}

	holdLease(lease, name, now, timing)

	return lease
}

// holdLease makes name the holder and clears what the annotations said about earlier upgrades.
func holdLease(lease *coordinationv1.Lease, name string, now time.Time, timing leaseTiming) {
	seconds := int32(timing.duration / time.Second)
	at := metav1.NewMicroTime(now)

	lease.Spec.HolderIdentity = &name
	lease.Spec.LeaseDurationSeconds = &seconds
	lease.Spec.AcquireTime = &at
	lease.Spec.RenewTime = &at

	for _, key := range []string{annotationCancel, annotationCanceledBy, annotationResultOf, annotationResultPhase, annotationResultMessage} {
		delete(lease.Annotations, key)
	}
}

// unknownUser names the user of a cancel request that carries no name, such as one written into
// the Lease by hand.
const unknownUser = "an unknown user"

// renewLease renews the Lease of the upgrade name. It returns the user who asked to cancel the
// upgrade, if one did, and errLeaseLost when the Lease was deleted or another upgrade holds it.
// Only when it returns neither did it renew the Lease: a cancel request leaves the Lease as it
// is, so that it expires if the run does not stop.
func renewLease(ctx context.Context, kube kubernetes.Interface, name string, now time.Time) (canceledBy string, err error) {
	leases := kube.CoordinationV1().Leases(ServiceNamespace)

	lease, err := leases.Get(ctx, kubernetesUpgradeLease, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return "", fmt.Errorf("%w: the Lease %s/%s was deleted", errLeaseLost, ServiceNamespace, kubernetesUpgradeLease)
	}

	if err != nil {
		return "", fmt.Errorf("reading the Lease %s/%s: %w", ServiceNamespace, kubernetesUpgradeLease, err)
	}

	switch {
	case lease.Spec.HolderIdentity == nil || *lease.Spec.HolderIdentity == "":
		return "", fmt.Errorf("%w: the Lease %s/%s was released", errLeaseLost, ServiceNamespace, kubernetesUpgradeLease)
	case *lease.Spec.HolderIdentity != name:
		return "", fmt.Errorf("%w: Kubernetes upgrade %s holds it now", errLeaseLost, *lease.Spec.HolderIdentity)
	case lease.Annotations[annotationCancel] == name:
		if user := lease.Annotations[annotationCanceledBy]; user != "" {
			return user, nil
		}

		return unknownUser, nil
	}

	at := metav1.NewMicroTime(now)
	lease.Spec.RenewTime = &at

	if _, err = leases.Update(ctx, lease, metav1.UpdateOptions{FieldManager: fieldManager}); err != nil {
		return "", fmt.Errorf("renewing the Lease %s/%s: %w", ServiceNamespace, kubernetesUpgradeLease, err)
	}

	return "", nil
}

// requestCancel asks the run of the upgrade name, on whichever node it runs, to stop: the run
// finds the request when it next renews the Lease.
func requestCancel(ctx context.Context, kube kubernetes.Interface, name, user string) error {
	leases := kube.CoordinationV1().Leases(ServiceNamespace)

	// a renewal may write the Lease between the read and the write here, so a conflict is read
	// again rather than returned
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		lease, err := leases.Get(ctx, kubernetesUpgradeLease, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			return errNotRunning
		}

		if err != nil {
			return fmt.Errorf("reading the Lease %s/%s: %w", ServiceNamespace, kubernetesUpgradeLease, err)
		}

		if lease.Spec.HolderIdentity == nil || *lease.Spec.HolderIdentity != name {
			return errNotRunning
		}

		if lease.Annotations == nil {
			lease.Annotations = map[string]string{}
		}

		lease.Annotations[annotationCancel] = name
		lease.Annotations[annotationCanceledBy] = user

		if _, err = leases.Update(ctx, lease, metav1.UpdateOptions{FieldManager: fieldManager}); err != nil {
			return fmt.Errorf("writing the cancel request into the Lease %s/%s: %w", ServiceNamespace, kubernetesUpgradeLease, err)
		}

		return nil
	})
	if err != nil {
		return fmt.Errorf("asking Kubernetes upgrade %s to stop: %w", name, err)
	}

	return nil
}

// leaseResult is the result of an upgrade kept on the Lease.
type leaseResult struct {
	phase, message string
}

// releaseLease clears the holder of the Lease if it is still the upgrade name. A result is kept
// in the annotations of the Lease when the run could not write it into the ConfigMap.
func releaseLease(ctx context.Context, kube kubernetes.Interface, name string, result *leaseResult) error {
	leases := kube.CoordinationV1().Leases(ServiceNamespace)

	lease, err := leases.Get(ctx, kubernetesUpgradeLease, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil
	}

	if err != nil {
		return fmt.Errorf("reading the Lease %s/%s: %w", ServiceNamespace, kubernetesUpgradeLease, err)
	}

	if lease.Spec.HolderIdentity == nil || *lease.Spec.HolderIdentity != name {
		return nil
	}

	lease.Spec.HolderIdentity = nil

	delete(lease.Annotations, annotationCancel)
	delete(lease.Annotations, annotationCanceledBy)

	if result != nil {
		if lease.Annotations == nil {
			lease.Annotations = map[string]string{}
		}

		message := result.message
		if len(message) > maxResultMessage {
			message = message[:maxResultMessage]
		}

		lease.Annotations[annotationResultOf] = name
		lease.Annotations[annotationResultPhase] = result.phase
		lease.Annotations[annotationResultMessage] = message
	}

	if _, err = leases.Update(ctx, lease, metav1.UpdateOptions{FieldManager: fieldManager}); err != nil {
		return fmt.Errorf("releasing the Lease %s/%s: %w", ServiceNamespace, kubernetesUpgradeLease, err)
	}

	return nil
}

func recordName(upgrade string) string {
	return kubernetesUpgradeRecordPrefix + upgrade
}

// record is a Kubernetes upgrade as its ConfigMap stores it.
type record struct {
	upgrade KubernetesUpgrade
	log     []string
	// resourceVersion is the version of the ConfigMap the record was read from or written to.
	resourceVersion string
}

func (r *record) configMap() (*corev1.ConfigMap, error) {
	spec, err := json.Marshal(r.upgrade.Spec)
	if err != nil {
		return nil, fmt.Errorf("encoding the spec of Kubernetes upgrade %s: %w", r.upgrade.Name, err)
	}

	status, err := json.Marshal(r.upgrade.Status)
	if err != nil {
		return nil, fmt.Errorf("encoding the status of Kubernetes upgrade %s: %w", r.upgrade.Name, err)
	}

	labels := map[string]string{
		labelManagedBy:         fieldManager,
		labelKubernetesUpgrade: r.upgrade.Name,
	}

	for k, v := range r.upgrade.Labels {
		labels[k] = v
	}

	return &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:            recordName(r.upgrade.Name),
			Namespace:       ServiceNamespace,
			Labels:          labels,
			ResourceVersion: r.resourceVersion,
		},
		Data: map[string]string{
			recordKeySpec:   string(spec),
			recordKeyStatus: string(status),
			recordKeyLog:    joinLog(r.log),
		},
	}, nil
}

// recordOf reads the record of an upgrade from its ConfigMap.
func recordOf(cm *corev1.ConfigMap) (*record, error) {
	name := cm.Labels[labelKubernetesUpgrade]
	if name == "" {
		return nil, fmt.Errorf("ConfigMap %s/%s has no label %s", cm.Namespace, cm.Name, labelKubernetesUpgrade)
	}

	r := &record{resourceVersion: cm.ResourceVersion}

	r.upgrade.APIVersion = GroupVersion
	r.upgrade.Kind = "KubernetesUpgrade"
	r.upgrade.Name = name
	r.upgrade.UID = cm.UID
	r.upgrade.CreationTimestamp = cm.CreationTimestamp

	if node := cm.Labels[NodeLabel]; node != "" {
		r.upgrade.Labels = map[string]string{NodeLabel: node}
	}

	if err := json.Unmarshal([]byte(cm.Data[recordKeySpec]), &r.upgrade.Spec); err != nil {
		return nil, fmt.Errorf("decoding the spec of Kubernetes upgrade %s in ConfigMap %s/%s: %w", name, cm.Namespace, cm.Name, err)
	}

	if err := json.Unmarshal([]byte(cm.Data[recordKeyStatus]), &r.upgrade.Status); err != nil {
		return nil, fmt.Errorf("decoding the status of Kubernetes upgrade %s in ConfigMap %s/%s: %w", name, cm.Namespace, cm.Name, err)
	}

	if text := cm.Data[recordKeyLog]; text != "" {
		r.log = strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	}

	return r, nil
}

func joinLog(lines []string) string {
	if len(lines) == 0 {
		return ""
	}

	return strings.Join(lines, "\n") + "\n"
}

// appendLog adds lines to a log and drops the oldest lines beyond maxLogLines and maxLogBytes.
func appendLog(log []string, lines ...string) []string {
	log = append(log, lines...)

	if len(log) > maxLogLines {
		log = log[len(log)-maxLogLines:]
	}

	size := 0
	for _, line := range log {
		size += len(line) + 1
	}

	for size > maxLogBytes && len(log) > 0 {
		size -= len(log[0]) + 1
		log = log[1:]
	}

	return log
}

func createRecord(ctx context.Context, kube kubernetes.Interface, k *kind, r *record) error {
	cm, err := r.configMap()
	if err != nil {
		return err
	}

	created, err := kube.CoreV1().ConfigMaps(ServiceNamespace).Create(ctx, cm, metav1.CreateOptions{FieldManager: fieldManager})
	if apierrors.IsAlreadyExists(err) {
		return apierrors.NewAlreadyExists(groupResource(k), r.upgrade.Name)
	}

	if err != nil {
		return errUnavailable("saving Kubernetes upgrade %s in ConfigMap %s/%s: %s", r.upgrade.Name, ServiceNamespace, cm.Name, err)
	}

	r.resourceVersion = created.ResourceVersion
	r.upgrade.UID = created.UID

	return nil
}

// updateRecord writes the record over its ConfigMap. Only the run of the upgrade writes its
// record, so a conflict means only that the version the run knows is old: it is read again.
func updateRecord(ctx context.Context, kube kubernetes.Interface, r *record) error {
	cm, err := r.configMap()
	if err != nil {
		return err
	}

	configMaps := kube.CoreV1().ConfigMaps(ServiceNamespace)

	updated, err := configMaps.Update(ctx, cm, metav1.UpdateOptions{FieldManager: fieldManager})
	if apierrors.IsConflict(err) {
		current, getErr := configMaps.Get(ctx, cm.Name, metav1.GetOptions{})
		if getErr != nil {
			return fmt.Errorf("reading ConfigMap %s/%s again: %w", ServiceNamespace, cm.Name, getErr)
		}

		cm.ResourceVersion = current.ResourceVersion
		updated, err = configMaps.Update(ctx, cm, metav1.UpdateOptions{FieldManager: fieldManager})
	}

	if err != nil {
		return fmt.Errorf("writing ConfigMap %s/%s: %w", ServiceNamespace, cm.Name, err)
	}

	r.resourceVersion = updated.ResourceVersion

	return nil
}

func getRecord(ctx context.Context, kube kubernetes.Interface, k *kind, name string) (*record, error) {
	cm, err := kube.CoreV1().ConfigMaps(ServiceNamespace).Get(ctx, recordName(name), metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil, errNotFound(k, name)
	}

	if err != nil {
		return nil, errUnavailable("reading Kubernetes upgrade %s from ConfigMap %s/%s: %s", name, ServiceNamespace, recordName(name), err)
	}

	if cm.Labels[labelKubernetesUpgrade] != name || cm.Labels[labelManagedBy] != fieldManager {
		return nil, errNotFound(k, name)
	}

	return recordOf(cm)
}

// listRecords returns the upgrades kept in kube-system. A ConfigMap that does not decode is
// logged and left out, so that one damaged record does not hide the others.
func listRecords(ctx context.Context, kube kubernetes.Interface, logger *zap.Logger) ([]*record, error) {
	list, err := kube.CoreV1().ConfigMaps(ServiceNamespace).List(ctx, metav1.ListOptions{LabelSelector: recordSelector})
	if err != nil {
		return nil, errUnavailable("listing the ConfigMaps of Kubernetes upgrades in %s: %s", ServiceNamespace, err)
	}

	records := make([]*record, 0, len(list.Items))

	for i := range list.Items {
		r, err := recordOf(&list.Items[i])
		if err != nil {
			logger.Warn("leaving a damaged Kubernetes upgrade record out of the list; delete the ConfigMap or repair it",
				zap.String("configmap", ServiceNamespace+"/"+list.Items[i].Name), zap.Error(err))

			continue
		}

		records = append(records, r)
	}

	return records, nil
}

// pruneRecords deletes the oldest finished upgrades beyond maxRecords. An upgrade whose record
// says it runs is never deleted.
func pruneRecords(ctx context.Context, kube kubernetes.Interface, logger *zap.Logger) error {
	records, err := listRecords(ctx, kube, logger)
	if err != nil {
		return err
	}

	excess := len(records) - maxRecords
	if excess <= 0 {
		return nil
	}

	finished := slices.DeleteFunc(records, func(r *record) bool { return inProgress(r.upgrade.Status.Phase) })

	slices.SortFunc(finished, func(a, b *record) int {
		if c := startOf(a).Compare(startOf(b)); c != 0 {
			return c
		}

		return strings.Compare(a.upgrade.Name, b.upgrade.Name)
	})

	for _, r := range finished[:min(excess, len(finished))] {
		if err := deleteRecord(ctx, kube, r.upgrade.Name); err != nil {
			return err
		}

		logger.Info("deleted an old Kubernetes upgrade record", zap.String("name", r.upgrade.Name), zap.Int("kept", maxRecords))
	}

	return nil
}

func startOf(r *record) time.Time {
	if r.upgrade.Status.StartTime != nil {
		return r.upgrade.Status.StartTime.Time
	}

	return r.upgrade.CreationTimestamp.Time
}

func deleteRecord(ctx context.Context, kube kubernetes.Interface, name string) error {
	err := kube.CoreV1().ConfigMaps(ServiceNamespace).Delete(ctx, recordName(name), metav1.DeleteOptions{})
	if err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("deleting ConfigMap %s/%s: %w", ServiceNamespace, recordName(name), err)
	}

	return nil
}

// inProgress reports whether a phase belongs to an upgrade that has not ended.
func inProgress(phase string) bool {
	return phase == PhaseAccepted || phase == PhaseRunning
}

// interruptedMessage explains an upgrade whose run ended without writing its result.
func interruptedMessage(node string) string {
	return fmt.Sprintf("the upgrade was interrupted: its run on control plane node %s ended without writing its result, "+
		"because nodeapi stopped or could not reach the cluster API; the log subresource shows the steps written before, "+
		"and the log of nodeservice %s.nodeapi holds the rest; create a new KubernetesUpgrade to continue", node, node)
}

// reconcileInterrupted reports the result of an upgrade whose status says it runs but which no
// longer holds the Lease: the result its run kept on the Lease, or Failed when the node or
// nodeapi stopped during the run.
func reconcileInterrupted(r *record, lease leaseState) {
	status := &r.upgrade.Status

	if !inProgress(status.Phase) {
		return
	}

	if lease.active && lease.holder == r.upgrade.Name {
		return
	}

	node := r.upgrade.Labels[NodeLabel]

	if lease.lease != nil && lease.lease.Annotations[annotationResultOf] == r.upgrade.Name {
		status.Phase = lease.lease.Annotations[annotationResultPhase]
		status.Message = fmt.Sprintf("%s (the run on control plane node %s could not write this result into ConfigMap %s/%s; "+
			"the log subresource may miss the last steps, which the log of nodeservice %s.nodeapi holds)",
			lease.lease.Annotations[annotationResultMessage], node, ServiceNamespace, recordName(r.upgrade.Name), node)

		return
	}

	status.Phase = PhaseFailed
	status.Message = interruptedMessage(node)
}

// markInterruptedAttempts bounds how often markInterrupted reads a record again after another
// write changed it in between.
const markInterruptedAttempts = 3

// markInterrupted writes the result into the record of an upgrade whose run ended without
// writing it, as reconcileInterrupted reports it from lease. Readers compare a record with the
// Lease, so the record reads the same when this write fails. A record that already holds a
// result is left as it is: the run may write its result late, and that result is the true one.
func markInterrupted(ctx context.Context, kube kubernetes.Interface, name string, lease leaseState, now time.Time) error {
	configMaps := kube.CoreV1().ConfigMaps(ServiceNamespace)
	lease.active = false

	for attempt := 1; ; attempt++ {
		cm, err := configMaps.Get(ctx, recordName(name), metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			return nil
		}

		if err != nil {
			return fmt.Errorf("reading ConfigMap %s/%s: %w", ServiceNamespace, recordName(name), err)
		}

		r, err := recordOf(cm)
		if err != nil {
			return err
		}

		if !inProgress(r.upgrade.Status.Phase) {
			return nil
		}

		reconcileInterrupted(r, lease)

		finished := metav1.NewTime(now.UTC().Truncate(time.Second))
		r.upgrade.Status.FinishTime = &finished

		updated, err := r.configMap()
		if err != nil {
			return err
		}

		// the resource version of the record read above makes the write fail if the run wrote in
		// between, and the record is then read and judged again
		_, err = configMaps.Update(ctx, updated, metav1.UpdateOptions{FieldManager: fieldManager})
		if apierrors.IsConflict(err) && attempt < markInterruptedAttempts {
			continue
		}

		if err != nil {
			return fmt.Errorf("writing ConfigMap %s/%s: %w", ServiceNamespace, recordName(name), err)
		}

		return nil
	}
}
