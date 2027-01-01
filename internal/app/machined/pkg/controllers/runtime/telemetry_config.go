// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package runtime

import (
	"context"
	"fmt"

	"github.com/cosi-project/runtime/pkg/controller"
	"github.com/cosi-project/runtime/pkg/safe"
	"github.com/cosi-project/runtime/pkg/state"
	"github.com/siderolabs/gen/optional"
	"go.uber.org/zap"

	"github.com/siderolabs/talos/pkg/machinery/resources/config"
	"github.com/siderolabs/talos/pkg/machinery/resources/runtime"
)

// TelemetryConfigController translates machine config telemetry settings into a COSI resource.
// Other controllers (TelemetryExporterController) watch the resource and react to changes.
type TelemetryConfigController struct{}

// Name implements controller.Controller interface.
func (ctrl *TelemetryConfigController) Name() string {
	return "runtime.TelemetryConfigController"
}

// Inputs implements controller.Controller interface.
func (ctrl *TelemetryConfigController) Inputs() []controller.Input {
	return []controller.Input{
		{
			Namespace: config.NamespaceName,
			Type:      config.MachineConfigType,
			ID:        optional.Some(config.ActiveID),
			Kind:      controller.InputWeak,
		},
	}
}

// Outputs implements controller.Controller interface.
func (ctrl *TelemetryConfigController) Outputs() []controller.Output {
	return []controller.Output{
		{
			Type: runtime.TelemetryConfigType,
			Kind: controller.OutputExclusive,
		},
	}
}

// Run implements controller.Controller interface.
//
//nolint:gocyclo
func (ctrl *TelemetryConfigController) Run(ctx context.Context, r controller.Runtime, _ *zap.Logger) error {
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-r.EventCh():
		}

		cfg, err := safe.ReaderGetByID[*config.MachineConfig](ctx, r, config.ActiveID)
		if err != nil && !state.IsNotFoundError(err) {
			return fmt.Errorf("error getting machine config: %w", err)
		}

		r.StartTrackingOutputs()

		if cfg != nil && cfg.Config().Machine() != nil {
			tel := cfg.Config().Machine().Telemetry()
			if tel != nil && tel.Endpoint() != "" {
				if err = safe.WriterModify(ctx, r, runtime.NewTelemetryConfig(), func(res *runtime.TelemetryConfig) error {
					res.TypedSpec().Endpoint = tel.Endpoint()
					res.TypedSpec().Insecure = tel.Insecure()
					res.TypedSpec().Interval = tel.Interval()
					res.TypedSpec().ResourceAttributes = tel.ResourceAttributes()

					return nil
				}); err != nil {
					return fmt.Errorf("error updating telemetry config: %w", err)
				}
			}
		}

		if err := safe.CleanupOutputs[*runtime.TelemetryConfig](ctx, r); err != nil {
			return err
		}
	}
}
