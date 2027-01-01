// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package nodeapi

import (
	"context"
	"fmt"
	"time"

	"github.com/cosi-project/runtime/pkg/safe"
	"github.com/cosi-project/runtime/pkg/state"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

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
// It validates the request and, unless this is a dry run, sets the manual-trigger flag
// in the EtcdBackupRequest COSI resource.  The backup controller picks it up within one
// second and starts the backup.
func (l *local) createEtcdBackup(ctx context.Context, k *kind, body []byte, dryRun bool) (object, error) {
	var backup EtcdBackup
	if err := decodeAction(k, body, &backup); err != nil {
		return nil, err
	}

	if !backup.Spec.Manual {
		return nil, apierrors.NewBadRequest("spec.manual must be true to request a manual backup")
	}

	// Dry-run: return a placeholder without triggering anything.
	if dryRun {
		node, err := l.nodeName(ctx)
		if err != nil {
			return nil, err
		}

		keyTimestamp := time.Now().UTC().Format("2006-01-02t15-04-05z")
		backup.APIVersion = GroupVersion
		backup.Kind = "EtcdBackup"
		backup.Name = node + "." + keyTimestamp
		backup.Status.Phase = PhaseDryRun
		backup.Status.Node = node

		return toObject(backup)
	}

	// Set the manual-trigger flag; the backup controller will clear it after starting the run.
	st := l.machine.Resources()

	if err := safe.StateModify(ctx, st, runtimeres.NewEtcdBackupRequest(), func(req *runtimeres.EtcdBackupRequest) error {
		req.TypedSpec().Manual = true

		return nil
	}); err != nil {
		if state.IsNotFoundError(err) {
			// Resource does not exist yet: create it.
			req := runtimeres.NewEtcdBackupRequest()
			req.TypedSpec().Manual = true

			if err2 := st.Create(ctx, req); err2 != nil {
				return nil, fmt.Errorf("failed to create backup request: %w", err2)
			}
		} else {
			return nil, fmt.Errorf("failed to set backup request: %w", err)
		}
	}

	node, err := l.nodeName(ctx)
	if err != nil {
		return nil, err
	}

	backup.APIVersion = GroupVersion
	backup.Kind = "EtcdBackup"
	backup.Name = node + ".manual"
	backup.Status.Phase = PhaseAccepted
	backup.Status.Node = node

	return toObject(backup)
}
