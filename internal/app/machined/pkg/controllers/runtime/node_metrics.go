// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package runtime

import (
	"context"
	"fmt"
	"slices"

	"github.com/cosi-project/runtime/pkg/controller"
	"github.com/cosi-project/runtime/pkg/safe"
	"github.com/cosi-project/runtime/pkg/state"
	"github.com/siderolabs/gen/optional"
	"go.uber.org/zap"

	"github.com/siderolabs/talos/internal/app/machined/pkg/system"
	"github.com/siderolabs/talos/internal/app/machined/pkg/system/services"
	"github.com/siderolabs/talos/pkg/machinery/constants"
	"github.com/siderolabs/talos/pkg/machinery/resources/config"
)

// MetricsdServiceManager is the part of the v1alpha1 service subsystem that the NodeMetricsController uses.
type MetricsdServiceManager interface {
	IsRunning(id string) (system.Service, bool, error)
	Load(services ...system.Service) []string
	Start(serviceIDs ...string) error
	Unload(ctx context.Context, serviceIDs ...string) error
}

// NodeMetricsController runs metricsd while the machine configuration has a NodeMetricsConfig document.
type NodeMetricsController struct {
	V1Alpha1Services MetricsdServiceManager
}

// Name implements controller.Controller interface.
func (ctrl *NodeMetricsController) Name() string {
	return "runtime.NodeMetricsController"
}

// Inputs implements controller.Controller interface.
func (ctrl *NodeMetricsController) Inputs() []controller.Input {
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
func (ctrl *NodeMetricsController) Outputs() []controller.Output {
	return nil
}

// Run implements controller.Controller interface.
func (ctrl *NodeMetricsController) Run(ctx context.Context, r controller.Runtime, logger *zap.Logger) error {
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-r.EventCh():
		}

		desired, err := ctrl.desiredService(ctx, r)
		if err != nil {
			return err
		}

		if err := ctrl.reconcile(ctx, logger, desired); err != nil {
			return err
		}

		r.ResetRestartBackoff()
	}
}

// desiredService returns nil if metricsd should not run.
func (ctrl *NodeMetricsController) desiredService(ctx context.Context, r controller.Reader) (*services.Metricsd, error) {
	machineConfig, err := safe.ReaderGetByID[*config.MachineConfig](ctx, r, config.ActiveID)
	if err != nil {
		if state.IsNotFoundError(err) {
			return nil, nil
		}

		return nil, fmt.Errorf("error getting machine config: %w", err)
	}

	metricsConfig := machineConfig.Config().NodeMetricsConfig()
	if metricsConfig == nil {
		return nil, nil
	}

	return &services.Metricsd{
		ListenAddresses: metricsConfig.ListenAddresses(),
		AllowedSubnets:  metricsConfig.AllowedSubnets(),
	}, nil
}

// reconcile leaves a service with the same settings as it is, also when it was stopped: an operator who
// stops it with `talosctl service metricsd stop` keeps it stopped, as with other services.
func (ctrl *NodeMetricsController) reconcile(ctx context.Context, logger *zap.Logger, desired *services.Metricsd) error {
	svc, _, err := ctrl.V1Alpha1Services.IsRunning(constants.MetricsdServiceID)
	if err == nil {
		loaded, ok := svc.(*services.Metricsd)

		if ok && desired != nil && slices.Equal(loaded.ListenAddresses, desired.ListenAddresses) && slices.Equal(loaded.AllowedSubnets, desired.AllowedSubnets) {
			return nil
		}

		logger.Info("stopping the node metrics service")

		if err = ctrl.V1Alpha1Services.Unload(ctx, constants.MetricsdServiceID); err != nil {
			return fmt.Errorf("error stopping the node metrics service: %w", err)
		}
	}

	if desired == nil {
		return nil
	}

	if ids := ctrl.V1Alpha1Services.Load(desired); len(ids) == 0 {
		// the node is shutting down and does not accept new services
		return nil
	}

	logger.Info("starting the node metrics service", zap.Stringers("listen", desired.ListenAddresses), zap.Stringers("allow", desired.AllowedSubnets))

	if err = ctrl.V1Alpha1Services.Start(constants.MetricsdServiceID); err != nil {
		return fmt.Errorf("error starting the node metrics service: %w", err)
	}

	return nil
}
