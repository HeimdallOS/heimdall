// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package nodeapi

import (
	"context"
	"fmt"

	"github.com/google/go-containerregistry/pkg/name"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation/field"

	machineapi "github.com/siderolabs/talos/pkg/machinery/api/machine"
)

// Upgrade asks a node to install an operating system image through machined.
type Upgrade struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata"`
	Spec              UpgradeSpec  `json:"spec"`
	Status            ActionStatus `json:"status,omitzero"`
}

// UpgradeSpec controls installation. Preserve defaults to true to retain data.
type UpgradeSpec struct {
	NodeName   string `json:"nodeName"`
	Image      string `json:"image"`
	Preserve   *bool  `json:"preserve,omitempty"`
	Stage      bool   `json:"stage,omitempty"`
	Force      bool   `json:"force,omitempty"`
	RebootMode string `json:"rebootMode,omitempty"`
}

func (l *local) createUpgrade(ctx context.Context, k *kind, body []byte, dryRun bool) (object, error) {
	var upgrade Upgrade
	if err := decodeAction(k, body, &upgrade); err != nil {
		return nil, err
	}
	req, err := validateUpgrade(k, &upgrade)
	if err != nil {
		return nil, err
	}
	if err := l.checkTarget(ctx, k, upgrade.Name, upgrade.Spec.NodeName); err != nil {
		return nil, err
	}
	upgrade.Labels = map[string]string{NodeLabel: upgrade.Spec.NodeName}
	if dryRun {
		upgrade.Status = ActionStatus{Phase: PhaseDryRun, Message: "request is valid; image availability and installation have not been checked"}
		return toObject(upgrade)
	}
	actorID, err := l.machine.Upgrade(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("upgrading node %s to %s: %w", upgrade.Spec.NodeName, upgrade.Spec.Image, err)
	}
	upgrade.Status = ActionStatus{Phase: PhaseAccepted, ActorID: actorID, Message: "machined accepted the upgrade; acceptance does not mean installation has completed"}
	return toObject(upgrade)
}

func validateUpgrade(k *kind, upgrade *Upgrade) (*machineapi.UpgradeRequest, error) {
	spec := &upgrade.Spec
	errs := checkActionMeta(k, upgrade.TypeMeta, &upgrade.ObjectMeta, spec.NodeName)
	if _, err := name.ParseReference(spec.Image); err != nil {
		errs = append(errs, field.Invalid(field.NewPath("spec", "image"), spec.Image, "use an OCI installer image reference"))
	}
	mode := machineapi.UpgradeRequest_DEFAULT
	switch spec.RebootMode {
	case "", "default":
	case "powercycle":
		mode = machineapi.UpgradeRequest_POWERCYCLE
	default:
		errs = append(errs, field.NotSupported(field.NewPath("spec", "rebootMode"), spec.RebootMode, []string{"default", "powercycle"}))
	}
	if len(errs) > 0 {
		return nil, errInvalid(k, upgrade.Name, errs)
	}
	preserve := true
	if spec.Preserve != nil {
		preserve = *spec.Preserve
	}
	return &machineapi.UpgradeRequest{Image: spec.Image, Preserve: preserve, Stage: spec.Stage, Force: spec.Force, RebootMode: mode}, nil
}
