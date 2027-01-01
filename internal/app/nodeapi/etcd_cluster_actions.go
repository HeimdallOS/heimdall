// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package nodeapi

import (
	"context"
	"fmt"
	"slices"
	"time"

	"go.uber.org/zap"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/util/validation/field"

	machineapi "github.com/siderolabs/talos/pkg/machinery/api/machine"
	"github.com/siderolabs/talos/pkg/machinery/resources/etcd"
)

// Actions of an EtcdDowngrade.
const (
	downgradeValidate = "validate"
	downgradeEnable   = "enable"
	downgradeCancel   = "cancel"
)

// defragmentAnswerTimeout bounds how long a create request waits for etcd to defragment its database.
// It stays below forwardTimeout, so that the control plane which forwarded the request still gets the
// answer.
var defragmentAnswerTimeout = 12 * time.Second

// defragmentRun is how long a defragmentation may go on once the request has returned.
const defragmentRun = 30 * time.Minute

// createEtcdRemoval checks an EtcdRemoval and, unless it is a dry run, has this node remove the member
// from the etcd cluster. etcd itself refuses a removal that would cost it the quorum.
func (l *local) createEtcdRemoval(ctx context.Context, k *kind, body []byte, dryRun bool) (object, error) {
	var removal EtcdRemoval

	if err := decodeAction(k, body, &removal); err != nil {
		return nil, err
	}

	spec := removal.Spec

	id, errs := parseMemberID(spec.MemberID)
	errs = append(checkActionMeta(k, removal.TypeMeta, &removal.ObjectMeta, spec.NodeName), errs...)

	if len(errs) > 0 {
		return nil, errInvalid(k, removal.Name, errs)
	}

	if err := l.checkTarget(ctx, k, removal.Name, spec.NodeName); err != nil {
		return nil, err
	}

	member, err := l.removableMember(ctx, k, removal.Name, id)
	if err != nil {
		return nil, err
	}

	removal.Labels = map[string]string{NodeLabel: spec.NodeName}
	removal.Status.Hostname = member.GetHostname()
	label := fmt.Sprintf("%s (%s)", etcd.FormatMemberID(id), member.GetHostname())

	if dryRun {
		removal.Status.Phase = PhaseDryRun
		removal.Status.Message = fmt.Sprintf("node %s would remove the member %s from the etcd cluster; the effect on quorum has not been checked", spec.NodeName, label)

		return toObject(removal)
	}

	if err := l.machine.EtcdRemoveMember(ctx, id); err != nil {
		return nil, apierrors.NewBadRequest(fmt.Sprintf("node %s could not remove the etcd member %s: %s", spec.NodeName, label, err))
	}

	removal.Status.Phase = PhaseAccepted
	removal.Status.Message = fmt.Sprintf("node %s removed the member %s from the etcd cluster", spec.NodeName, label)

	return toObject(removal)
}

// parseMemberID reads spec.memberID, which is in hex, as kubectl get etcdmembers shows it.
func parseMemberID(value string) (uint64, field.ErrorList) {
	path := field.NewPath("spec", "memberID")

	if value == "" {
		return 0, field.ErrorList{field.Required(path, "name the member by its ID, as kubectl get etcdmembers shows it")}
	}

	id, err := etcd.ParseMemberID(value)
	if err != nil {
		return 0, field.ErrorList{field.Invalid(path, value, "must be a member ID in hex, such as 8e9e05c52164694d")}
	}

	return id, nil
}

// removableMember finds the member with the ID, and refuses to remove the only one.
func (l *local) removableMember(ctx context.Context, k *kind, name string, id uint64) (*machineapi.EtcdMember, error) {
	path := field.NewPath("spec", "memberID")

	members, err := l.machine.EtcdMembers(ctx)
	if err != nil {
		return nil, errUnavailable("reading the etcd members: %s", err)
	}

	i := slices.IndexFunc(members, func(m *machineapi.EtcdMember) bool { return m.GetId() == id })
	if i < 0 {
		return nil, errInvalid(k, name, field.ErrorList{
			field.Invalid(path, etcd.FormatMemberID(id), "etcd has no such member; kubectl get etcdmembers lists them"),
		})
	}

	if len(members) == 1 {
		return nil, errInvalid(k, name, field.ErrorList{field.Forbidden(path, "this is the only etcd member")})
	}

	return members[i], nil
}

// createEtcdDefragment checks an EtcdDefragment and, unless it is a dry run, defragments the etcd
// database on this node.
func (l *local) createEtcdDefragment(ctx context.Context, k *kind, body []byte, dryRun bool) (object, error) {
	var defragment EtcdDefragment

	if err := decodeAction(k, body, &defragment); err != nil {
		return nil, err
	}

	node := defragment.Spec.NodeName

	if errs := checkActionMeta(k, defragment.TypeMeta, &defragment.ObjectMeta, node); len(errs) > 0 {
		return nil, errInvalid(k, defragment.Name, errs)
	}

	if err := l.checkTarget(ctx, k, defragment.Name, node); err != nil {
		return nil, err
	}

	defragment.Labels = map[string]string{NodeLabel: node}

	if dryRun {
		defragment.Status.Phase = PhaseDryRun
		defragment.Status.Message = fmt.Sprintf("node %s would defragment its etcd database", node)

		return toObject(defragment)
	}

	pending, err := l.startDefragment()
	if err != nil {
		return nil, apierrors.NewBadRequest(fmt.Sprintf("node %s could not defragment its etcd database: %s", node, err))
	}

	defragment.Status.Phase = PhaseAccepted
	defragment.Status.Message = fmt.Sprintf("node %s defragmented its etcd database", node)

	if pending {
		defragment.Status.Message = fmt.Sprintf("node %s is still defragmenting its etcd database; the end is written to the log of the nodeapi service", node)
	}

	return toObject(defragment)
}

// startDefragment asks machined to defragment the etcd database and waits for its answer for
// defragmentAnswerTimeout. machined answers when etcd is done, which can take longer than a request
// may; then the defragmentation goes on in the background and pending is true.
func (l *local) startDefragment() (pending bool, err error) {
	done := make(chan error, 1)

	go func() {
		// etcd must not be interrupted when the client disconnects or the request times out
		ctx, cancel := context.WithTimeout(context.Background(), defragmentRun)
		defer cancel()

		done <- l.machine.EtcdDefragment(ctx)
	}()

	timer := time.NewTimer(defragmentAnswerTimeout)
	defer timer.Stop()

	select {
	case err = <-done:
		return false, err
	case <-timer.C:
		go func() {
			if err := <-done; err != nil {
				l.logger.Warn("defragmenting etcd failed after its request returned", zap.Error(err))

				return
			}

			l.logger.Info("defragmenting etcd completed after its request returned")
		}()

		return true, nil
	}
}

// createEtcdDowngrade checks an EtcdDowngrade and passes it to etcd. A dry run has etcd validate the
// downgrade and changes nothing.
func (l *local) createEtcdDowngrade(ctx context.Context, k *kind, body []byte, dryRun bool) (object, error) {
	var downgrade EtcdDowngrade

	if err := decodeAction(k, body, &downgrade); err != nil {
		return nil, err
	}

	spec := downgrade.Spec

	errs := checkActionMeta(k, downgrade.TypeMeta, &downgrade.ObjectMeta, spec.NodeName)
	if errs = append(errs, checkDowngrade(spec)...); len(errs) > 0 {
		return nil, errInvalid(k, downgrade.Name, errs)
	}

	if err := l.checkTarget(ctx, k, downgrade.Name, spec.NodeName); err != nil {
		return nil, err
	}

	downgrade.Labels = map[string]string{NodeLabel: spec.NodeName}

	if dryRun && spec.Action == downgradeCancel {
		downgrade.Status.Phase = PhaseDryRun
		downgrade.Status.Message = "the downgrade of etcd would be canceled"

		return toObject(downgrade)
	}

	action := spec.Action
	if dryRun {
		action = downgradeValidate
	}

	clusterVersion, err := l.machine.EtcdDowngrade(ctx, action, spec.Version)
	if err != nil {
		return nil, apierrors.NewBadRequest(fmt.Sprintf("etcd refused to %s the downgrade: %s", action, err))
	}

	downgrade.Status.ClusterVersion = clusterVersion
	downgrade.Status.Phase = PhaseAccepted
	downgrade.Status.Message = downgradeMessages[action](spec.Version)

	if dryRun {
		downgrade.Status.Phase = PhaseDryRun
	}

	return toObject(downgrade)
}

// downgradeMessages say what an action did.
var downgradeMessages = map[string]func(version string) string{
	downgradeValidate: func(version string) string {
		return fmt.Sprintf("etcd can be downgraded to %s; nothing was changed", version)
	},
	downgradeEnable: func(version string) string {
		return fmt.Sprintf("the downgrade of etcd to %s is enabled", version)
	},
	downgradeCancel: func(string) string { return "the downgrade of etcd is canceled" },
}

// checkDowngrade validates spec.action and spec.version.
func checkDowngrade(spec EtcdDowngradeSpec) field.ErrorList {
	actionPath, versionPath := field.NewPath("spec", "action"), field.NewPath("spec", "version")

	switch spec.Action {
	case downgradeValidate, downgradeEnable:
		if spec.Version == "" {
			return field.ErrorList{field.Required(versionPath, "name the etcd version to downgrade to")}
		}
	case downgradeCancel:
		if spec.Version != "" {
			return field.ErrorList{field.Forbidden(versionPath, "a downgrade is canceled without a version")}
		}
	case "":
		return field.ErrorList{field.Required(actionPath, "must be validate, enable or cancel")}
	default:
		return field.ErrorList{field.NotSupported(actionPath, spec.Action, []string{downgradeValidate, downgradeEnable, downgradeCancel})}
	}

	return nil
}
