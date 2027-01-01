// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package nodeapi

import (
	"context"
	"fmt"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/util/validation/field"

	machineapi "github.com/siderolabs/talos/pkg/machinery/api/machine"
)

var applyModes = map[string]machineapi.ApplyConfigurationRequest_Mode{
	"":          machineapi.ApplyConfigurationRequest_AUTO,
	"auto":      machineapi.ApplyConfigurationRequest_AUTO,
	"no-reboot": machineapi.ApplyConfigurationRequest_NO_REBOOT,
	"staged":    machineapi.ApplyConfigurationRequest_STAGED,
	"try":       machineapi.ApplyConfigurationRequest_TRY,
}

// createMachineConfig applies a machine configuration to this node. A dry run goes to machined too,
// which checks the configuration and answers with the changes it would make.
func (l *local) createMachineConfig(ctx context.Context, k *kind, body []byte, dryRun bool) (object, error) {
	var mc MachineConfig

	if err := decodeAction(k, body, &mc); err != nil {
		return nil, err
	}

	req, err := validateMachineConfig(k, &mc)
	if err != nil {
		return nil, err
	}

	node := mc.Spec.NodeName

	if err := l.checkTarget(ctx, k, mc.Name, node); err != nil {
		return nil, err
	}

	req.DryRun = dryRun

	result, err := l.machine.ApplyConfiguration(ctx, req)
	if err != nil {
		return nil, apierrors.NewBadRequest(fmt.Sprintf("node %s refused the configuration: %s", node, err))
	}

	mc.Labels = map[string]string{NodeLabel: node}
	mc.Status.Warnings = result.GetWarnings()
	mc.Status.ModeDetails = result.GetModeDetails()
	mc.Status.Phase = PhaseAccepted
	mc.Status.Message = fmt.Sprintf("node %s accepted the configuration", node)

	if dryRun {
		mc.Status.Phase = PhaseDryRun
		mc.Status.Message = fmt.Sprintf("the configuration is valid for node %s; nothing was changed", node)
	}

	return toObject(mc)
}

// validateMachineConfig checks the fields of a MachineConfig and builds the request for machined.
func validateMachineConfig(k *kind, mc *MachineConfig) (*machineapi.ApplyConfigurationRequest, error) {
	spec := mc.Spec
	errs := checkActionMeta(k, mc.TypeMeta, &mc.ObjectMeta, spec.NodeName)

	if spec.Data == "" {
		errs = append(errs, field.Required(field.NewPath("spec", "data"), "give the full machine configuration"))
	}

	mode, ok := applyModes[spec.Mode]
	if !ok {
		errs = append(errs, field.NotSupported(field.NewPath("spec", "mode"), spec.Mode, []string{"auto", "no-reboot", "staged", "try"}))
	}

	timeout, err := tryModeTimeout(&spec)
	if err != nil {
		errs = append(errs, err)
	}

	if len(errs) > 0 {
		return nil, errInvalid(k, mc.Name, errs)
	}

	return &machineapi.ApplyConfigurationRequest{Data: []byte(spec.Data), Mode: mode, TryModeTimeout: timeout}, nil
}

// tryModeTimeout reads spec.tryModeTimeout, which only means something in the mode "try".
func tryModeTimeout(spec *MachineConfigSpec) (*durationpb.Duration, *field.Error) {
	if spec.TryModeTimeout == "" {
		return nil, nil
	}

	path := field.NewPath("spec", "tryModeTimeout")

	if spec.Mode != "try" {
		return nil, field.Forbidden(path, "only the mode try has a timeout")
	}

	d, err := time.ParseDuration(spec.TryModeTimeout)
	if err != nil || d <= 0 {
		return nil, field.Invalid(path, spec.TryModeTimeout, "must be a positive duration, such as 1m30s")
	}

	return durationpb.New(d), nil
}
