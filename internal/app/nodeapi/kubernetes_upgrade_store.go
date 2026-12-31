// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package nodeapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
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

	// leaseDuration is how long the Lease stays valid without a renewal: longer than a restart
	// of kube-apiserver, during which the run cannot renew it.
	leaseDuration = 5 * time.Minute
	// leaseRenewInterval is how often a run renews its Lease.
	leaseRenewInterval = 30 * time.Second

	// maxLogLines and maxLogBytes bound the log a ConfigMap keeps, well below the size limit
	// of an object; older lines are dropped first.
	maxLogLines = 1000
	maxLogBytes = 512 * 1024

	recordKeySpec   = "spec"
	recordKeyStatus = "status"
	recordKeyLog    = "log"
)

// errLeaseLost is returned when another upgrade holds the Lease of a run.
var errLeaseLost = errors.New("another Kubernetes upgrade took the lock of this one")

// leaseState is who holds the Lease, and whether the holder still renews it.
type leaseState struct {
	holder string
	active bool
	lease  *coordinationv1.Lease
}

func readLease(ctx context.Context, kube kubernetes.Interface, now time.Time) (leaseState, error) {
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

	state.active = state.holder != "" && !leaseExpired(lease, now)

	return state, nil
}

func leaseExpired(lease *coordinationv1.Lease, now time.Time) bool {
	if lease.Spec.RenewTime == nil || lease.Spec.LeaseDurationSeconds == nil {
		return true
	}

	expiry := lease.Spec.RenewTime.Add(time.Duration(*lease.Spec.LeaseDurationSeconds) * time.Second)

	return now.After(expiry)
}

// errUpgradeRunning refuses an upgrade while another one holds the Lease.
func errUpgradeRunning(k *kind, name, holder string) error {
	return apierrors.NewConflict(groupResource(k), name, fmt.Errorf(
		"Kubernetes upgrade %s is running; only one runs at a time, so wait until kubectl get kubernetesupgrade %s shows Succeeded or Failed", holder, holder))
}

// acquireLease takes the Lease for the upgrade name, or refuses with a Conflict that names the
// upgrade which holds it. An expired Lease is taken over; then it returns the name of the
// upgrade that held it, whose run was interrupted.
func acquireLease(ctx context.Context, kube kubernetes.Interface, k *kind, name string, now time.Time) (string, error) {
	state, err := readLease(ctx, kube, now)
	if err != nil {
		return "", err
	}

	if state.active {
		return "", errUpgradeRunning(k, name, state.holder)
	}

	leases := kube.CoordinationV1().Leases(ServiceNamespace)

	if state.lease == nil {
		_, err = leases.Create(ctx, newLease(name, now), metav1.CreateOptions{FieldManager: fieldManager})
	} else {
		lease := state.lease.DeepCopy()
		holdLease(lease, name, now)

		// the resource version in the object makes the update fail if another node took the
		// Lease since it was read
		_, err = leases.Update(ctx, lease, metav1.UpdateOptions{FieldManager: fieldManager})
	}

	switch {
	case apierrors.IsAlreadyExists(err), apierrors.IsConflict(err):
		return "", apierrors.NewConflict(groupResource(k), name, errors.New(
			"another Kubernetes upgrade was created at the same moment and holds the lock; see kubectl get kubernetesupgrades"))
	case err != nil:
		return "", errUnavailable("taking the Lease %s/%s for Kubernetes upgrade %s: %s", ServiceNamespace, kubernetesUpgradeLease, name, err)
	}

	if state.holder == name {
		return "", nil
	}

	return state.holder, nil
}

func newLease(name string, now time.Time) *coordinationv1.Lease {
	lease := &coordinationv1.Lease{
		ObjectMeta: metav1.ObjectMeta{
			Name:      kubernetesUpgradeLease,
			Namespace: ServiceNamespace,
			Labels:    map[string]string{labelManagedBy: fieldManager},
		},
	}

	holdLease(lease, name, now)

	return lease
}

func holdLease(lease *coordinationv1.Lease, name string, now time.Time) {
	seconds := int32(leaseDuration / time.Second)
	at := metav1.NewMicroTime(now)

	lease.Spec.HolderIdentity = &name
	lease.Spec.LeaseDurationSeconds = &seconds
	lease.Spec.AcquireTime = &at
	lease.Spec.RenewTime = &at
}

// renewLease renews the Lease of the upgrade name, and returns errLeaseLost when another
// upgrade holds it.
func renewLease(ctx context.Context, kube kubernetes.Interface, name string, now time.Time) error {
	leases := kube.CoordinationV1().Leases(ServiceNamespace)

	lease, err := leases.Get(ctx, kubernetesUpgradeLease, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("reading the Lease %s/%s: %w", ServiceNamespace, kubernetesUpgradeLease, err)
	}

	if lease.Spec.HolderIdentity == nil || *lease.Spec.HolderIdentity != name {
		return errLeaseLost
	}

	at := metav1.NewMicroTime(now)
	lease.Spec.RenewTime = &at

	if _, err = leases.Update(ctx, lease, metav1.UpdateOptions{FieldManager: fieldManager}); err != nil {
		return fmt.Errorf("renewing the Lease %s/%s: %w", ServiceNamespace, kubernetesUpgradeLease, err)
	}

	return nil
}

// releaseLease clears the holder of the Lease if it is still the upgrade name.
func releaseLease(ctx context.Context, kube kubernetes.Interface, name string) error {
	leases := kube.CoordinationV1().Leases(ServiceNamespace)

	lease, err := leases.Get(ctx, kubernetesUpgradeLease, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("reading the Lease %s/%s: %w", ServiceNamespace, kubernetesUpgradeLease, err)
	}

	if lease.Spec.HolderIdentity == nil || *lease.Spec.HolderIdentity != name {
		return nil
	}

	lease.Spec.HolderIdentity = nil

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

	if cm.Labels[labelKubernetesUpgrade] != name {
		return nil, errNotFound(k, name)
	}

	return recordOf(cm)
}

func listRecords(ctx context.Context, kube kubernetes.Interface) ([]*record, error) {
	list, err := kube.CoreV1().ConfigMaps(ServiceNamespace).List(ctx, metav1.ListOptions{LabelSelector: labelKubernetesUpgrade})
	if err != nil {
		return nil, errUnavailable("listing the ConfigMaps of Kubernetes upgrades in %s: %s", ServiceNamespace, err)
	}

	records := make([]*record, 0, len(list.Items))

	for i := range list.Items {
		r, err := recordOf(&list.Items[i])
		if err != nil {
			return nil, err
		}

		records = append(records, r)
	}

	return records, nil
}

// inProgress reports whether a phase belongs to an upgrade that has not ended.
func inProgress(phase string) bool {
	return phase == PhaseAccepted || phase == PhaseRunning
}

// interruptedMessage explains an upgrade whose run ended without writing its result.
func interruptedMessage(node string) string {
	return fmt.Sprintf("the upgrade was interrupted: nodeapi on control plane node %s stopped before the upgrade finished, "+
		"so its lock expired; read the log subresource and the log of the nodeapi service of that node, then create a new KubernetesUpgrade", node)
}

// reconcileInterrupted reports an upgrade as Failed when its status says it runs but it no
// longer holds the Lease, which happens when the node or nodeapi stopped during the run.
func reconcileInterrupted(r *record, lease leaseState) {
	status := &r.upgrade.Status

	if !inProgress(status.Phase) {
		return
	}

	if lease.active && lease.holder == r.upgrade.Name {
		return
	}

	status.Phase = PhaseFailed
	status.Message = interruptedMessage(r.upgrade.Labels[NodeLabel])
}

// markInterrupted writes the Failed phase into the record of an upgrade whose expired Lease was
// taken over. Readers compare a record with the Lease, so the record reads as interrupted even
// when this write fails.
func markInterrupted(ctx context.Context, kube kubernetes.Interface, name string, now time.Time) error {
	cm, err := kube.CoreV1().ConfigMaps(ServiceNamespace).Get(ctx, recordName(name), metav1.GetOptions{})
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

	reconcileInterrupted(r, leaseState{})

	finished := metav1.NewTime(now.UTC().Truncate(time.Second))
	r.upgrade.Status.FinishTime = &finished

	return updateRecord(ctx, kube, r)
}
