// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package nodeapi

import (
	"context"
	"fmt"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/util/validation/field"

	machineapi "github.com/siderolabs/talos/pkg/machinery/api/machine"
	"github.com/siderolabs/talos/pkg/machinery/resources/etcd"
)

// createEtcdAlarmDisarm disarms all etcd alarms on the control plane node the request names.
func (l *local) createEtcdAlarmDisarm(ctx context.Context, k *kind, body []byte, dryRun bool) (object, error) {
	var disarm EtcdAlarmDisarm
	if err := decodeAction(k, body, &disarm); err != nil {
		return nil, err
	}

	errs := checkActionMeta(k, disarm.TypeMeta, &disarm.ObjectMeta, disarm.Spec.NodeName)
	if len(errs) > 0 {
		return nil, errInvalid(k, disarm.Name, errs)
	}

	if err := l.checkTarget(ctx, k, disarm.Name, disarm.Spec.NodeName); err != nil {
		return nil, err
	}

	disarm.Labels = map[string]string{NodeLabel: disarm.Spec.NodeName}

	if dryRun {
		disarm.Status.Phase = PhaseDryRun
		disarm.Status.Message = fmt.Sprintf("node %s etcd alarms would be disarmed", disarm.Spec.NodeName)

		return toObject(disarm)
	}

	alarms, err := l.machine.EtcdAlarmDisarm(ctx)
	if err != nil {
		return nil, apierrors.NewBadRequest(fmt.Sprintf("disarming etcd alarms on %s: %s", disarm.Spec.NodeName, err))
	}

	disarm.Status.Phase = PhaseAccepted

	disarm.Status.Alarms = alarmEntries(alarms)
	if len(disarm.Status.Alarms) == 0 {
		disarm.Status.Message = fmt.Sprintf("node %s had no etcd alarms to disarm", disarm.Spec.NodeName)
	} else {
		disarm.Status.Message = fmt.Sprintf("node %s disarmed %d etcd alarm(s)", disarm.Spec.NodeName, len(disarm.Status.Alarms))
	}

	return toObject(disarm)
}

// alarmEntries converts the protobuf alarm list to our API type.
func alarmEntries(alarms []*machineapi.EtcdMemberAlarm) []EtcdAlarmEntry {
	entries := make([]EtcdAlarmEntry, 0, len(alarms))
	for _, a := range alarms {
		entries = append(entries, EtcdAlarmEntry{
			MemberID: etcd.FormatMemberID(a.GetMemberId()),
			Alarm:    strings.TrimPrefix(a.GetAlarm().String(), "ALARM_"),
		})
	}

	return entries
}

// createEtcdForfeitLeadership asks the local etcd member to give up leadership.
func (l *local) createEtcdForfeitLeadership(ctx context.Context, k *kind, body []byte, dryRun bool) (object, error) {
	var forfeit EtcdForfeitLeadership
	if err := decodeAction(k, body, &forfeit); err != nil {
		return nil, err
	}

	errs := checkActionMeta(k, forfeit.TypeMeta, &forfeit.ObjectMeta, forfeit.Spec.NodeName)
	if len(errs) > 0 {
		return nil, errInvalid(k, forfeit.Name, errs)
	}

	if err := l.checkTarget(ctx, k, forfeit.Name, forfeit.Spec.NodeName); err != nil {
		return nil, err
	}

	if err := l.checkForfeitQuorum(ctx, k, &forfeit); err != nil {
		return nil, err
	}

	forfeit.Labels = map[string]string{NodeLabel: forfeit.Spec.NodeName}

	if dryRun {
		forfeit.Status.Phase = PhaseDryRun
		forfeit.Status.Message = fmt.Sprintf("node %s etcd leadership would be forfeited", forfeit.Spec.NodeName)

		return toObject(forfeit)
	}

	newLeader, err := l.machine.EtcdForfeitLeadership(ctx)
	if err != nil {
		return nil, apierrors.NewBadRequest(fmt.Sprintf("forfeiting etcd leadership on %s: %s", forfeit.Spec.NodeName, err))
	}

	forfeit.Status.Phase = PhaseAccepted
	forfeit.Status.NewLeader = newLeader
	forfeit.Status.Message = fmt.Sprintf("node %s forfeited etcd leadership; new leader is %s", forfeit.Spec.NodeName, newLeader)

	return toObject(forfeit)
}

// checkForfeitQuorum refuses to forfeit leadership when no other member could take over.
func (l *local) checkForfeitQuorum(ctx context.Context, k *kind, forfeit *EtcdForfeitLeadership) error {
	members, err := l.machine.EtcdMembers(ctx)
	if err != nil {
		return errUnavailable("reading the etcd members: %s", err)
	}

	if len(members) <= 1 {
		return errInvalid(k, forfeit.Name, field.ErrorList{
			field.Forbidden(field.NewPath("spec", "nodeName"),
				"refusing to forfeit leadership: this is the only etcd member"),
		})
	}

	return nil
}
