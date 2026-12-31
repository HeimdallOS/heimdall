// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package nodeapi

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/cosi-project/runtime/pkg/safe"
	"github.com/cosi-project/runtime/pkg/state"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/rand"
	"k8s.io/apimachinery/pkg/util/validation/field"
	sigsjson "sigs.k8s.io/json"
	sigsyaml "sigs.k8s.io/yaml"

	"github.com/siderolabs/talos/cmd/talosctl/pkg/talos/destructive"
	machineapi "github.com/siderolabs/talos/pkg/machinery/api/machine"
	"github.com/siderolabs/talos/pkg/machinery/client"
	"github.com/siderolabs/talos/pkg/machinery/config/machine"
	"github.com/siderolabs/talos/pkg/machinery/resources/block"
	"github.com/siderolabs/talos/pkg/machinery/resources/cluster"
	"github.com/siderolabs/talos/pkg/machinery/resources/config"
	"github.com/siderolabs/talos/pkg/machinery/resources/etcd"
	"github.com/siderolabs/talos/pkg/machinery/version"
)

var rebootModes = map[string]machineapi.RebootRequest_Mode{
	"":           machineapi.RebootRequest_DEFAULT,
	"default":    machineapi.RebootRequest_DEFAULT,
	"powercycle": machineapi.RebootRequest_POWERCYCLE,
	"force":      machineapi.RebootRequest_FORCE,
}

var resetModes = map[string]machineapi.ResetRequest_WipeMode{
	"":            machineapi.ResetRequest_ALL,
	"all":         machineapi.ResetRequest_ALL,
	"system-disk": machineapi.ResetRequest_SYSTEM_DISK,
	"user-disks":  machineapi.ResetRequest_USER_DISKS,
}

// decodeAction decodes the body of a create request into out, refusing unknown fields,
// so that a misspelled field such as confirmNodename is an error and not ignored.
func decodeAction(k *kind, body []byte, out any) error {
	raw, err := sigsyaml.YAMLToJSON(body)
	if err != nil {
		return apierrors.NewBadRequest(fmt.Sprintf("the %s object cannot be decoded: %s", k.Kind, err))
	}

	// field names are matched exactly, unlike encoding/json, which ignores their case
	strictErrs, err := sigsjson.UnmarshalStrict(raw, out)
	if err != nil {
		return apierrors.NewBadRequest(fmt.Sprintf("the %s object cannot be decoded: %s", k.Kind, err))
	}

	if len(strictErrs) > 0 {
		return apierrors.NewBadRequest(fmt.Sprintf("the %s object has fields this API does not know: %s", k.Kind, errors.Join(strictErrs...)))
	}

	return nil
}

// checkActionMeta validates apiVersion, kind and the target node, and fills in the name.
func checkActionMeta(k *kind, tm metav1.TypeMeta, om *metav1.ObjectMeta, nodeName string) field.ErrorList {
	var errs field.ErrorList

	if tm.APIVersion != GroupVersion {
		errs = append(errs, field.Invalid(field.NewPath("apiVersion"), tm.APIVersion, "must be "+GroupVersion))
	}

	if tm.Kind != k.Kind {
		errs = append(errs, field.Invalid(field.NewPath("kind"), tm.Kind, "must be "+k.Kind))
	}

	if nodeName == "" {
		errs = append(errs, field.Required(field.NewPath("spec", "nodeName"), "name the node, as kubectl get nodes shows it"))
	}

	if om.Name == "" {
		prefix := om.GenerateName
		if prefix == "" {
			prefix = nodeName + "-"
		}

		om.Name = prefix + rand.String(5)
	}

	om.CreationTimestamp = metav1.NewTime(time.Now().UTC().Truncate(time.Second))

	return errs
}

// checkTarget refuses an action meant for another node, which can only happen when a client
// talks to a node directly.
func (l *local) checkTarget(ctx context.Context, k *kind, name, nodeName string) error {
	local, err := l.nodeName(ctx)
	if err != nil {
		return err
	}

	if nodeName != local {
		return errInvalid(k, name, field.ErrorList{
			field.Invalid(field.NewPath("spec", "nodeName"), nodeName, fmt.Sprintf("this request reached node %q; send it to that node or through the cluster API", local)),
		})
	}

	return nil
}

func (l *local) createReboot(ctx context.Context, k *kind, body []byte, dryRun bool) (object, error) {
	var reboot Reboot

	if err := decodeAction(k, body, &reboot); err != nil {
		return nil, err
	}

	errs := checkActionMeta(k, reboot.TypeMeta, &reboot.ObjectMeta, reboot.Spec.NodeName)

	mode, ok := rebootModes[reboot.Spec.Mode]
	if !ok {
		errs = append(errs, field.NotSupported(field.NewPath("spec", "mode"), reboot.Spec.Mode, []string{"default", "powercycle", "force"}))
	}

	if len(errs) > 0 {
		return nil, errInvalid(k, reboot.Name, errs)
	}

	if err := l.checkTarget(ctx, k, reboot.Name, reboot.Spec.NodeName); err != nil {
		return nil, err
	}

	reboot.Labels = map[string]string{NodeLabel: reboot.Spec.NodeName}

	if dryRun {
		reboot.Status = ActionStatus{Phase: PhaseDryRun, Message: fmt.Sprintf("node %s would reboot; the etcd quorum has not been checked", reboot.Spec.NodeName)}

		return toObject(reboot)
	}

	if reboot.Spec.AllowQuorumLoss {
		ctx = client.WithQuorumLossAllowed(ctx)
	}

	actorID, err := l.machine.Reboot(ctx, &machineapi.RebootRequest{Mode: mode})
	if err != nil {
		if refusal, ok := client.QuorumLossReason(err); ok {
			return nil, errQuorumLoss(k, reboot.Name, reboot.Spec.NodeName, "reboot", refusal)
		}

		return nil, rebootError(reboot.Spec.NodeName, err)
	}

	reboot.Status = ActionStatus{Phase: PhaseAccepted, ActorID: actorID, Message: fmt.Sprintf("node %s is rebooting", reboot.Spec.NodeName)}

	return toObject(reboot)
}

// rebootError tells a node which has refused to reboot from one which could not be asked.
func rebootError(nodeName string, err error) error {
	if status.Code(err) == codes.FailedPrecondition {
		return apierrors.NewBadRequest(fmt.Sprintf("node %s refused to reboot: %s", nodeName, err))
	}

	return fmt.Errorf("asking node %s to reboot: %w", nodeName, err)
}

// errQuorumLoss refuses an action, such as "reboot", because of its effect on etcd, and names the
// field that allows it.
func errQuorumLoss(k *kind, name, nodeName, action, refusal string) error {
	return errInvalid(k, name, field.ErrorList{
		field.Forbidden(field.NewPath("spec", "allowQuorumLoss"),
			fmt.Sprintf("%s; set spec.allowQuorumLoss to true to %s node %s anyway", refusal, action, nodeName)),
	})
}

// createReset checks a Reset against the rules talosctl applies and, unless it is a dry run, asks
// the node to reset itself.
func (l *local) createReset(ctx context.Context, k *kind, body []byte, dryRun bool) (object, error) {
	var reset Reset

	if err := decodeAction(k, body, &reset); err != nil {
		return nil, err
	}

	mode, err := l.validateReset(ctx, k, &reset)
	if err != nil {
		return nil, err
	}

	spec := reset.Spec
	options := destructive.ResetOptions{
		Graceful:           spec.Graceful == nil || *spec.Graceful,
		Reboot:             spec.Reboot,
		Mode:               mode,
		SystemLabelsToWipe: spec.SystemLabelsToWipe,
		UserDisksToWipe:    spec.UserDisksToWipe,
	}

	facts := destructive.CollectNodeFacts(ctx, spec.NodeName, factsClient{l})
	plan := destructive.NewResetPlan(options, []destructive.NodeFacts{facts})

	if refusal := plan.Refusal(); refusal != nil && !spec.AllowQuorumLoss {
		return nil, errQuorumLoss(k, reset.Name, spec.NodeName, "reset", refusal.Error())
	}

	reset.Labels = map[string]string{NodeLabel: spec.NodeName}
	reset.Status = planStatus(plan, facts)

	if dryRun {
		reset.Status.Phase = PhaseDryRun
		reset.Status.Message = fmt.Sprintf("node %s would be reset", spec.NodeName)

		return toObject(reset)
	}

	if spec.AllowQuorumLoss {
		// machined counts the etcd members too
		ctx = client.WithQuorumLossAllowed(ctx)
	}

	actorID, err := l.machine.Reset(ctx, resetRequest(options))
	if err != nil {
		// machined counts right before the node stops, so it can refuse what was fine a moment ago
		if refusal, ok := client.QuorumLossReason(err); ok {
			return nil, errQuorumLoss(k, reset.Name, spec.NodeName, "reset", refusal)
		}

		return nil, apierrors.NewBadRequest(fmt.Sprintf("node %s refused the reset: %s", spec.NodeName, err))
	}

	reset.Status.Phase = PhaseAccepted
	reset.Status.ActorID = actorID
	reset.Status.Message = fmt.Sprintf("node %s is resetting", spec.NodeName)

	return toObject(reset)
}

// validateReset checks the fields of a Reset, that it targets this node, and that it names the
// node's hostname as confirmation. It returns the wipe mode the reset asks for.
func (l *local) validateReset(ctx context.Context, k *kind, reset *Reset) (machineapi.ResetRequest_WipeMode, error) {
	spec := reset.Spec

	errs := checkActionMeta(k, reset.TypeMeta, &reset.ObjectMeta, spec.NodeName)

	mode, ok := resetModes[spec.Mode]
	if !ok {
		errs = append(errs, field.NotSupported(field.NewPath("spec", "mode"), spec.Mode, []string{"all", "system-disk", "user-disks"}))
	}

	if len(errs) > 0 {
		return mode, errInvalid(k, reset.Name, errs)
	}

	if err := l.checkTarget(ctx, k, reset.Name, spec.NodeName); err != nil {
		return mode, err
	}

	hostname, err := l.hostname(ctx)
	if err != nil {
		return mode, err
	}

	return mode, checkConfirmation(k, reset.Name, spec.ConfirmNodeName, hostname)
}

// checkConfirmation refuses a reset whose spec.confirmNodeName is not the hostname of the node.
func checkConfirmation(k *kind, name, confirmation, hostname string) error {
	if confirmation == hostname {
		return nil
	}

	path := field.NewPath("spec", "confirmNodeName")
	detail := fmt.Sprintf("must be %q, the hostname of the node: the reset wipes that node, so name it to confirm", hostname)

	if confirmation == "" {
		return errInvalid(k, name, field.ErrorList{field.Required(path, detail)})
	}

	return errInvalid(k, name, field.ErrorList{field.Invalid(path, confirmation, detail)})
}

// planStatus describes in the status of a Reset what the reset wipes and what it does to etcd.
func planStatus(plan destructive.ResetPlan, facts destructive.NodeFacts) ResetStatus {
	status := ResetStatus{
		Wipes:   plan.Wipes(facts),
		Summary: plan.Render(),
	}

	if plan.Etcd.Known && plan.Etcd.Members > 0 {
		status.Etcd = &ResetEtcdStatus{
			Members:   plan.Etcd.Members,
			Remaining: plan.Etcd.Remaining(),
			Quorum:    plan.Etcd.Quorum(),
			Removed:   plan.Etcd.Targeted,
			Unchecked: plan.Etcd.Unchecked,
		}
	}

	return status
}

// resetRequest builds the node API request for a checked reset.
func resetRequest(options destructive.ResetOptions) *machineapi.ResetRequest {
	request := &machineapi.ResetRequest{
		Graceful:        options.Graceful,
		Reboot:          options.Reboot,
		Mode:            options.Mode,
		UserDisksToWipe: options.UserDisksToWipe,
	}

	for _, label := range options.SystemLabelsToWipe {
		request.SystemPartitionsToWipe = append(request.SystemPartitionsToWipe, &machineapi.ResetPartitionSpec{Label: label, Wipe: true})
	}

	return request
}

// factsClient reads the facts a reset is checked against from the node itself,
// with the same rules talosctl applies.
type factsClient struct {
	l *local
}

// Version returns the HeimdallOS version this node runs.
func (f factsClient) Version(context.Context) (string, error) { return version.Tag, nil }

// Hostname returns the hostname of the node.
func (f factsClient) Hostname(ctx context.Context) (string, error) { return f.l.hostname(ctx) }

// MachineType returns whether the node is a control plane or a worker.
func (f factsClient) MachineType(ctx context.Context) (machine.Type, error) {
	res, err := safe.StateGetByID[*config.MachineType](ctx, f.l.machine.Resources(), config.MachineTypeID)
	if err != nil {
		return machine.TypeUnknown, fmt.Errorf("reading the machine type: %w", err)
	}

	return res.MachineType(), nil
}

// SystemDisk returns the device path of the disk the node boots from.
func (f factsClient) SystemDisk(ctx context.Context) (string, error) {
	res, err := safe.StateGetByID[*block.SystemDisk](ctx, f.l.machine.Resources(), block.SystemDiskID)
	if err != nil {
		return "", fmt.Errorf("reading the system disk: %w", err)
	}

	return res.TypedSpec().DevPath, nil
}

// LocalEtcdMemberID returns the ID of the etcd member on this node, or an empty string when the
// node runs no member.
func (f factsClient) LocalEtcdMemberID(ctx context.Context) (string, error) {
	res, err := safe.StateGetByID[*etcd.Member](ctx, f.l.machine.Resources(), etcd.LocalMemberID)
	if err != nil {
		if state.IsNotFoundError(err) {
			return "", nil
		}

		return "", fmt.Errorf("reading the local etcd member: %w", err)
	}

	return res.TypedSpec().MemberID, nil
}

// EtcdMembers returns the members of the etcd cluster as this node sees them.
func (f factsClient) EtcdMembers(ctx context.Context) ([]destructive.EtcdMember, error) {
	members, err := f.l.machine.EtcdMembers(ctx)
	if err != nil {
		return nil, fmt.Errorf("listing the etcd members: %w", err)
	}

	if members == nil {
		return nil, errors.New("node returned no etcd member list")
	}

	result := make([]destructive.EtcdMember, 0, len(members))

	for _, m := range members {
		result = append(result, destructive.EtcdMember{
			ID:        etcd.FormatMemberID(m.GetId()),
			Hostname:  m.GetHostname(),
			ClientURL: destructive.FirstURL(m.GetClientUrls()),
			Learner:   m.GetIsLearner(),
		})
	}

	return result, nil
}

// EtcdMemberHealth asks another etcd member for its status over etcd's client
// API, with the credentials of the member on this node. A member that does not
// answer counts as lost for the quorum check, as in talosctl.
func (f factsClient) EtcdMemberHealth(ctx context.Context, member destructive.EtcdMember) error {
	if member.ClientURL == "" {
		return errors.New("the member has no client URL")
	}

	return f.l.machine.EtcdMemberStatus(ctx, member.ClientURL)
}

// ClusterMembers returns the hostnames of the cluster members that discovery knows.
func (f factsClient) ClusterMembers(ctx context.Context) ([]string, error) {
	items, err := safe.StateListAll[*cluster.Member](ctx, f.l.machine.Resources())
	if err != nil {
		return nil, fmt.Errorf("listing the cluster members: %w", err)
	}

	var hostnames []string

	for res := range items.All() {
		hostnames = append(hostnames, res.TypedSpec().Hostname)
	}

	return hostnames, nil
}
