// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package nodeapi

import (
	"context"
	"fmt"
	"time"

	"github.com/cosi-project/runtime/pkg/safe"
	"github.com/cosi-project/runtime/pkg/state"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation/field"

	runtimeres "github.com/siderolabs/talos/pkg/machinery/resources/runtime"
)

// etcdBackups lists all EtcdBackupStatus COSI resources as EtcdBackup objects.
func (l *local) etcdBackups(ctx context.Context, node string) ([]object, error) {
	st := l.machine.Resources()

	list, err := safe.StateListAll[*runtimeres.EtcdBackupStatus](ctx, st)
	if err != nil {
		return nil, fmt.Errorf("failed to list etcd backups: %w", err)
	}

	items := make([]object, 0, list.Len())

	for res := range list.All() {
		spec := res.TypedSpec()

		backup := EtcdBackup{
			APIVersion: GroupVersion,
			Kind:       "EtcdBackup",
			ObjectMeta: objectMeta(node, res.Metadata().ID()),
			Status: EtcdBackupStatus{
				Node:      spec.Node,
				SizeBytes: spec.SizeBytes,
				S3Key:     spec.S3Key,
				MemberID:  spec.MemberID,
				Phase:     string(spec.Phase),
				Error:     spec.Error,
			},
		}

		if !spec.StartedAt.IsZero() {
			t := metav1.NewTime(spec.StartedAt)
			backup.Status.StartedAt = &t
		}

		if !spec.CompletedAt.IsZero() {
			t := metav1.NewTime(spec.CompletedAt)
			backup.Status.CompletedAt = &t
		}

		obj, err := toObject(backup)
		if err != nil {
			return nil, err
		}

		items = append(items, obj)
	}

	return items, nil
}

// createEtcdBackup handles a kubectl create on EtcdBackup.
//
// Unlike most create resources, EtcdBackup is control-plane-only (backups run
// on the node that holds etcd), so spec.nodeName is required and checkTarget
// enforces it. The manual-trigger flag is set in a singleton COSI resource;
// the backup controller picks it up within one second.
func (l *local) createEtcdBackup(ctx context.Context, k *kind, body []byte, dryRun bool) (object, error) {
	var backup EtcdBackup
	if err := decodeAction(k, body, &backup); err != nil {
		return nil, err
	}

	errs := checkActionMeta(k, backup.TypeMeta, &backup.ObjectMeta, backup.Spec.NodeName)
	if !backup.Spec.Manual {
		errs = append(errs, field.Invalid(field.NewPath("spec", "manual"), backup.Spec.Manual, "must be true to request a manual backup"))
	}

	if len(errs) > 0 {
		return nil, errInvalid(k, backup.Name, errs)
	}

	if err := l.checkTarget(ctx, k, backup.Name, backup.Spec.NodeName); err != nil {
		return nil, err
	}

	// EtcdBackupConfig is a controlplane-only document; only control-plane nodes run the backup controller.
	controlPlane, err := l.isControlPlane(ctx)
	if err != nil {
		return nil, err
	}

	if !controlPlane {
		return nil, errInvalid(k, backup.Name, field.ErrorList{
			field.Forbidden(field.NewPath("spec", "nodeName"), "etcd backups can only be triggered on control-plane nodes"),
		})
	}

	backup.Labels = map[string]string{NodeLabel: backup.Spec.NodeName}

	keyTimestamp := formatBackupTimestamp(time.Now().UTC())
	statusID := backup.Spec.NodeName + "." + keyTimestamp

	if dryRun {
		backup.Status.Phase = PhaseDryRun
		backup.Status.Node = backup.Spec.NodeName
		// Assign the name that would be used so callers can poll by it.
		backup.Name = statusID

		return toObject(backup)
	}

	// Set the manual-trigger flag; the backup controller clears it after starting the run.
	if err := l.setBackupRequest(ctx, true); err != nil {
		return nil, fmt.Errorf("failed to request manual backup: %w", err)
	}

	backup.Status.Phase = PhaseAccepted
	backup.Status.Node = backup.Spec.NodeName
	// Return the name that will appear in kubectl get etcdbackups once the backup starts.
	// The actual name written by the controller uses the same timestamp format but the
	// exact value depends on when the controller goroutine runs; direct polling by name
	// is therefore unreliable — use kubectl get etcdbackups instead.
	backup.Name = statusID

	return toObject(backup)
}

// setBackupRequest creates or updates the singleton EtcdBackupRequest COSI resource.
func (l *local) setBackupRequest(ctx context.Context, manual bool) error {
	st := l.machine.Resources()

	setFn := func(req *runtimeres.EtcdBackupRequest) error {
		req.TypedSpec().Manual = manual

		return nil
	}

	if err := safe.StateModify(ctx, st, runtimeres.NewEtcdBackupRequest(), setFn); err != nil {
		if !state.IsNotFoundError(err) {
			return fmt.Errorf("failed to modify backup request: %w", err)
		}

		return l.createOrRetryBackupRequest(ctx, st, setFn)
	}

	return nil
}

// createOrRetryBackupRequest handles the create path of setBackupRequest.
func (l *local) createOrRetryBackupRequest(ctx context.Context, st state.State, setFn func(*runtimeres.EtcdBackupRequest) error) error {
	req := runtimeres.NewEtcdBackupRequest()

	if err := setFn(req); err != nil {
		return err
	}

	if err := st.Create(ctx, req); err != nil {
		if !state.IsConflictError(err) {
			return fmt.Errorf("failed to create backup request: %w", err)
		}

		// Another concurrent create just beat us; retry the modify.
		if retryErr := safe.StateModify(ctx, st, runtimeres.NewEtcdBackupRequest(), setFn); retryErr != nil {
			return fmt.Errorf("failed to retry backup request modify: %w", retryErr)
		}
	}

	return nil
}

// formatBackupTimestamp returns an RFC3339-compact timestamp for use in Kubernetes
// resource names: colons and T/Z replaced to satisfy [a-z0-9.-] constraints.
func formatBackupTimestamp(t time.Time) string {
	s := t.UTC().Format(time.RFC3339)

	result := make([]byte, 0, len(s))

	for i := range len(s) {
		switch s[i] {
		case ':':
			result = append(result, '-')
		case 'T':
			result = append(result, 't')
		case 'Z':
			result = append(result, 'z')
		default:
			result = append(result, s[i])
		}
	}

	return string(result)
}
