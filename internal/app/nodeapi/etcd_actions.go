// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.
package nodeapi

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/util/validation/field"
)

// createEtcdRemoval removes an etcd member by its member ID.
func (l *local) createEtcdRemoval(ctx context.Context, k *kind, body []byte, dryRun bool) (object, error) {
	var r EtcdRemoval
	if err := decodeAction(k, body, &r); err != nil {
		return nil, err
	}

	errs := checkActionMeta(k, r.TypeMeta, &r.ObjectMeta, r.Spec.NodeName)

	if r.Spec.MemberID == 0 {
		errs = append(errs, field.Required(field.NewPath("spec", "memberID"),
			"provide the etcd member ID (use kubectl get etcdmembers to find it)"))
	}

	if len(errs) > 0 {
		return nil, errInvalid(k, r.Name, errs)
	}

	// EtcdRemoval is ClusterWide — accept requests for any CP node.
	if err := l.checkLocalNode(ctx, k, r.Name); err != nil {
		return nil, err
	}
	r.Labels = map[string]string{NodeLabel: r.Spec.NodeName}

	if dryRun {
		r.Status.Phase = PhaseDryRun
		r.Status.Message = fmt.Sprintf("member %d would be removed from etcd", r.Spec.MemberID)
		return toObject(r)
	}

	if err := l.machine.EtcdRemoveMember(ctx, r.Spec.MemberID); err != nil {
		return nil, apierrors.NewBadRequest(fmt.Sprintf("etcd member removal refused: %s", err))
	}

	r.Status.Phase = PhaseAccepted
	r.Status.Message = fmt.Sprintf("etcd member %s removed", memberIDHex(r.Spec.MemberID))
	return toObject(r)
}

// createEtcdDefragment defragments the etcd database on the named control plane node.
func (l *local) createEtcdDefragment(ctx context.Context, k *kind, body []byte, dryRun bool) (object, error) {
	var d EtcdDefragment
	if err := decodeAction(k, body, &d); err != nil {
		return nil, err
	}

	errs := checkActionMeta(k, d.TypeMeta, &d.ObjectMeta, d.Spec.NodeName)
	if len(errs) > 0 {
		return nil, errInvalid(k, d.Name, errs)
	}

	if err := l.checkLocalNode(ctx, k, d.Name); err != nil {
		return nil, err
	}
	d.Labels = map[string]string{NodeLabel: d.Spec.NodeName}

	if dryRun {
		d.Status.Phase = PhaseDryRun
		d.Status.Message = fmt.Sprintf("etcd on node %s would be defragmented", d.Spec.NodeName)
		return toObject(d)
	}

	if err := l.machine.EtcdDefragment(ctx); err != nil {
		return nil, apierrors.NewBadRequest(fmt.Sprintf("etcd defragment refused: %s", err))
	}

	d.Status.Phase = PhaseAccepted
	d.Status.Message = fmt.Sprintf("etcd on node %s is being defragmented", d.Spec.NodeName)
	return toObject(d)
}

// memberIDHex returns a member ID as a 0x-prefixed hex string.
func memberIDHex(id uint64) string {
	return "0x" + strings.ToUpper(strconv.FormatUint(id, 16))
}

// createEtcdDowngrade manages etcd version downgrade operations (validate/enable/cancel).
func (l *local) createEtcdDowngrade(ctx context.Context, k *kind, body []byte, dryRun bool) (object, error) {
	var d EtcdDowngrade
	if err := decodeAction(k, body, &d); err != nil {
		return nil, err
	}

	errs := checkActionMeta(k, d.TypeMeta, &d.ObjectMeta, d.Spec.NodeName)

	validActions := map[string]bool{"validate": true, "enable": true, "cancel": true}
	if d.Spec.Action == "" {
		errs = append(errs, field.Required(field.NewPath("spec", "action"),
			"action must be one of: validate, enable, cancel"))
	} else if !validActions[d.Spec.Action] {
		errs = append(errs, field.NotSupported(field.NewPath("spec", "action"),
			d.Spec.Action, []string{"validate", "enable", "cancel"}))
	}
	if d.Spec.Action != "cancel" && d.Spec.Version == "" {
		errs = append(errs, field.Required(field.NewPath("spec", "version"),
			"version is required for validate and enable actions"))
	}

	if len(errs) > 0 {
		return nil, errInvalid(k, d.Name, errs)
	}

	if err := l.checkLocalNode(ctx, k, d.Name); err != nil {
		return nil, err
	}
	d.Labels = map[string]string{NodeLabel: d.Spec.NodeName}

	if dryRun {
		d.Status.Phase = PhaseDryRun
		d.Status.Message = fmt.Sprintf("etcd downgrade %s %s would run on node %s",
			d.Spec.Action, d.Spec.Version, d.Spec.NodeName)
		return toObject(d)
	}

	var status string
	var err error
	switch d.Spec.Action {
	case "validate":
		status, err = l.machine.EtcdDowngradeValidate(ctx, d.Spec.Version)
	case "enable":
		status, err = l.machine.EtcdDowngradeEnable(ctx, d.Spec.Version)
	case "cancel":
		err = l.machine.EtcdDowngradeCancel(ctx)
	}
	if err != nil {
		return nil, apierrors.NewBadRequest(fmt.Sprintf("etcd downgrade %s refused: %s", d.Spec.Action, err))
	}

	d.Status.Phase = PhaseAccepted
	d.Status.ClusterDowngrade = status
	d.Status.Message = fmt.Sprintf("etcd downgrade %s accepted on node %s", d.Spec.Action, d.Spec.NodeName)
	return toObject(d)
}
