// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package nodeapi

import (
	"context"
	"fmt"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation/field"

	machineapi "github.com/siderolabs/talos/pkg/machinery/api/machine"
)

// MachineConfig submits a machine configuration to machined for validation and application.
// Responses omit the configuration because it can contain private keys.
type MachineConfig struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata"`
	Spec              MachineConfigSpec   `json:"spec"`
	Status            MachineConfigStatus `json:"status,omitzero"`
}

// MachineConfigSpec names the node and contains its configuration as YAML text.
type MachineConfigSpec struct {
	NodeName   string `json:"nodeName"`
	Config     string `json:"config,omitempty"`
	Mode       string `json:"mode,omitempty"`
	TryTimeout string `json:"tryTimeout,omitempty"`
}

// MachineConfigStatus reports validation warnings and the mode selected by machined.
type MachineConfigStatus struct {
	ActionStatus
	Mode     string   `json:"mode"`
	Warnings []string `json:"warnings,omitempty"`
}

var applyModes = map[string]machineapi.ApplyConfigurationRequest_Mode{
	"":          machineapi.ApplyConfigurationRequest_AUTO,
	"auto":      machineapi.ApplyConfigurationRequest_AUTO,
	"no-reboot": machineapi.ApplyConfigurationRequest_NO_REBOOT,
	"staged":    machineapi.ApplyConfigurationRequest_STAGED,
	"try":       machineapi.ApplyConfigurationRequest_TRY,
}

func (l *local) createMachineConfig(ctx context.Context, k *kind, body []byte, dryRun bool) (object, error) {
	var config MachineConfig
	if err := decodeAction(k, body, &config); err != nil {
		return nil, err
	}
	req, err := validateMachineConfig(k, &config, dryRun)
	if err != nil {
		return nil, err
	}
	if err := l.checkTarget(ctx, k, config.Name, config.Spec.NodeName); err != nil {
		return nil, err
	}
	result, err := l.machine.ApplyConfiguration(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("applying configuration on node %s: %w", config.Spec.NodeName, err)
	}
	config.Labels = map[string]string{NodeLabel: config.Spec.NodeName}
	config.Spec.Config = ""
	phase := PhaseAccepted
	if dryRun {
		phase = PhaseDryRun
	}
	config.Status = MachineConfigStatus{
		ActionStatus: ActionStatus{Phase: phase, Message: result.GetModeDetails()},
		Mode:         result.GetMode().String(), Warnings: result.GetWarnings(),
	}
	return toObject(config)
}

func validateMachineConfig(k *kind, config *MachineConfig, dryRun bool) (*machineapi.ApplyConfigurationRequest, error) {
	spec := &config.Spec
	errs := checkActionMeta(k, config.TypeMeta, &config.ObjectMeta, spec.NodeName)
	if spec.Config == "" {
		errs = append(errs, field.Required(field.NewPath("spec", "config"), "supply the machine configuration as YAML text"))
	}
	mode, ok := applyModes[spec.Mode]
	if !ok {
		errs = append(errs, field.NotSupported(field.NewPath("spec", "mode"), spec.Mode, []string{"auto", "no-reboot", "staged", "try"}))
	}
	var timeout *durationpb.Duration
	if spec.TryTimeout != "" {
		duration, err := time.ParseDuration(spec.TryTimeout)
		if err != nil || duration <= 0 || mode != machineapi.ApplyConfigurationRequest_TRY {
			errs = append(errs, field.Invalid(field.NewPath("spec", "tryTimeout"), spec.TryTimeout, "use a positive duration with mode try"))
		} else {
			timeout = durationpb.New(duration)
		}
	}
	if len(errs) > 0 {
		return nil, errInvalid(k, config.Name, errs)
	}
	return &machineapi.ApplyConfigurationRequest{Data: []byte(spec.Config), Mode: mode, DryRun: dryRun, TryModeTimeout: timeout}, nil
}
