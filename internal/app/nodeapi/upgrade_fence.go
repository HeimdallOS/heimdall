// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.
package nodeapi

import (
	"context"
	"fmt"
	"time"

	coordinationv1 "k8s.io/api/coordination/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation/field"

	"github.com/siderolabs/talos/pkg/machinery/config/machine"
)

const (
	upgradeFenceLease     = "heimdall-cp-upgrade-fence"
	upgradeFenceNamespace = "kube-node-lease"
	// upgradeFenceTTL is how long an upgrade fence is held. If nodeapi crashes while
	// holding the fence, it expires after this duration so upgrades are not blocked forever.
	upgradeFenceTTL = 30 * time.Minute
)

// acquireUpgradeFence creates or updates the upgrade fence Lease, claiming it for nodeName.
// It returns an error when another CP node is already upgrading.
// It returns (nil, nil) for worker nodes.
func (l *local) acquireUpgradeFence(ctx context.Context, k *kind, upgrade *Upgrade) (func(context.Context), error) {
	spec := upgrade.Spec
	if spec.AllowQuorumLoss {
		// caller explicitly opted out of quorum checks; skip the fence too
		return func(context.Context) {}, nil
	}

	facts := collectBasicFacts(ctx, spec.NodeName, factsClient{l})
	if facts.MachineType == machine.TypeWorker {
		// workers do not participate in etcd quorum; no fence needed
		return func(context.Context) {}, nil
	}

	if l.kubeClient == nil {
		// test or maintenance mode: skip fence
		return func(context.Context) {}, nil
	}
	kube, err := l.kubeClient(ctx)
	if err != nil {
		// No cluster credentials available (e.g. during first boot). Skip the fence
		// rather than blocking the upgrade; the quorum check still runs.
		return func(context.Context) {}, nil //nolint:nilerr
	}

	leases := kube.CoordinationV1().Leases(upgradeFenceNamespace)
	now := metav1.NewMicroTime(time.Now())
	ttlSec := int32(upgradeFenceTTL.Seconds())
	holder := spec.NodeName

	existing, err := leases.Get(ctx, upgradeFenceLease, metav1.GetOptions{})
	if err != nil && !apierrors.IsNotFound(err) {
		return nil, fmt.Errorf("reading upgrade fence: %w", err)
	}

	if err == nil {
		// Lease exists — check if still valid and held by someone else.
		if lh := existing.Spec.HolderIdentity; lh != nil && *lh != holder && *lh != "" {
			// Check expiry.
			if lt := existing.Spec.AcquireTime; lt != nil {
				ttl := time.Duration(ttlSec) * time.Second
				if time.Since(lt.Time) < ttl {
					return nil, errInvalid(k, upgrade.Name, field.ErrorList{
						field.Forbidden(field.NewPath("spec", "nodeName"),
							fmt.Sprintf("control plane node %q is already upgrading; "+
								"wait for it to finish or set spec.allowQuorumLoss to true to override", *lh)),
					})
				}
			}
		}
		// Claim or reclaim the lease.
		existing.Spec = coordinationv1.LeaseSpec{
			HolderIdentity:       &holder,
			AcquireTime:          &now,
			RenewTime:            &now,
			LeaseDurationSeconds: &ttlSec,
		}
		if _, err = leases.Update(ctx, existing, metav1.UpdateOptions{}); err != nil {
			return nil, fmt.Errorf("claiming upgrade fence: %w", err)
		}
	} else {
		// Create the lease.
		lease := &coordinationv1.Lease{
			ObjectMeta: metav1.ObjectMeta{
				Name:      upgradeFenceLease,
				Namespace: upgradeFenceNamespace,
			},
			Spec: coordinationv1.LeaseSpec{
				HolderIdentity:       &holder,
				AcquireTime:          &now,
				RenewTime:            &now,
				LeaseDurationSeconds: &ttlSec,
			},
		}
		if _, err = leases.Create(ctx, lease, metav1.CreateOptions{}); err != nil {
			return nil, fmt.Errorf("creating upgrade fence: %w", err)
		}
	}

	// Return a release function — call it when the upgrade is done or failed.
	release := func(rCtx context.Context) {
		empty := ""
		l2, err := leases.Get(rCtx, upgradeFenceLease, metav1.GetOptions{})
		if err != nil {
			return
		}
		if lh := l2.Spec.HolderIdentity; lh == nil || *lh != holder {
			return // someone else already reclaimed it
		}
		l2.Spec.HolderIdentity = &empty
		_, _ = leases.Update(rCtx, l2, metav1.UpdateOptions{})
	}
	return release, nil
}

// collectBasicFacts returns only the MachineType fact — enough to decide if a node is a worker.
// It does not make any outbound network calls.
func collectBasicFacts(ctx context.Context, nodeName string, fc factsClient) struct {
	MachineType machine.Type
} {
	mt, err := fc.MachineType(ctx)
	if err != nil {
		mt = machine.TypeUnknown
	}
	return struct{ MachineType machine.Type }{mt}
}
