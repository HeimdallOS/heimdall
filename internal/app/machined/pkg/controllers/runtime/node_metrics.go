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

	"github.com/siderolabs/talos/internal/app/machined/pkg/controllers/internal/servicefiles"
	"github.com/siderolabs/talos/internal/app/machined/pkg/system"
	"github.com/siderolabs/talos/internal/app/machined/pkg/system/services"
	"github.com/siderolabs/talos/internal/pkg/selinux/selabel"
	"github.com/siderolabs/talos/pkg/machinery/constants"
	"github.com/siderolabs/talos/pkg/machinery/resources/config"
	"github.com/siderolabs/talos/pkg/machinery/resources/secrets"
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

	// RuntimePath overrides constants.MetricsdRuntimePath in tests. The SELinux label is set
	// only on the default path.
	RuntimePath string
	// FileOwner overrides constants.MetricsdUserID in tests; -1 keeps the owner.
	FileOwner *int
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
		{
			Namespace: secrets.NamespaceName,
			Type:      secrets.NodeMetricsType,
			ID:        optional.Some(secrets.NodeMetricsID),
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

		if err := ctrl.reconcile(ctx, r, logger, desired); err != nil {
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
		TLS:             metricsConfig.TLSEnabled(),
		ClientCA:        metricsConfig.ClientCA(),
	}, nil
}

func (ctrl *NodeMetricsController) reconcile(ctx context.Context, r controller.Reader, logger *zap.Logger, desired *services.Metricsd) error {
	// first of all, so that nothing is served with old settings while the certificate is on its way
	if err := ctrl.stopOther(ctx, logger, desired); err != nil {
		return err
	}

	if desired == nil || !desired.TLS {
		if err := ctrl.runtimeDir().Remove(); err != nil {
			return fmt.Errorf("error removing the node metrics certificate: %w", err)
		}
	}

	if desired == nil {
		return nil
	}

	if desired.TLS {
		if ready, err := ctrl.writeCertificate(ctx, r, desired.ClientCA); err != nil || !ready {
			return err
		}
	}

	return ctrl.ensureRunning(logger, desired)
}

// stopOther stops the service unless it has the desired settings.
func (ctrl *NodeMetricsController) stopOther(ctx context.Context, logger *zap.Logger, desired *services.Metricsd) error {
	svc, _, err := ctrl.V1Alpha1Services.IsRunning(constants.MetricsdServiceID)
	if err != nil {
		return nil //nolint:nilerr // the service is not loaded
	}

	if loaded, ok := svc.(*services.Metricsd); ok && desired != nil && loaded.Equal(desired) {
		return nil
	}

	logger.Info("stopping the node metrics service")

	if err = ctrl.V1Alpha1Services.Unload(ctx, constants.MetricsdServiceID); err != nil {
		return fmt.Errorf("error stopping the node metrics service: %w", err)
	}

	return nil
}

// writeCertificate writes the files that metricsd reads. It returns false if there is no certificate
// yet; the controller runs again when there is one.
func (ctrl *NodeMetricsController) writeCertificate(ctx context.Context, r controller.Reader, clientCA string) (bool, error) {
	certs, err := safe.ReaderGetByID[*secrets.NodeMetrics](ctx, r, secrets.NodeMetricsID)
	if err != nil && !state.IsNotFoundError(err) {
		return false, fmt.Errorf("error getting the node metrics certificate: %w", err)
	}

	if certs == nil || certs.TypedSpec().Server == nil {
		return false, nil
	}

	// The certificate goes last: metricsd loads the pair when that file changes.
	if err = ctrl.runtimeDir().Write(
		servicefiles.File{Name: constants.MetricsdClientCAFilename, Contents: []byte(clientCA)},
		servicefiles.File{Name: constants.MetricsdKeyFilename, Contents: certs.TypedSpec().Server.Key},
		servicefiles.File{Name: constants.MetricsdCertFilename, Contents: certs.TypedSpec().Server.Crt},
	); err != nil {
		return false, fmt.Errorf("error writing the node metrics certificate: %w", err)
	}

	return true, nil
}

func (ctrl *NodeMetricsController) runtimeDir() servicefiles.Dir {
	dir := servicefiles.Dir{
		Path:  constants.MetricsdRuntimePath,
		Owner: constants.MetricsdUserID,
		Label: selabel.MetricsdRuntime(),
	}

	if ctrl.RuntimePath != "" {
		dir.Path, dir.Label = ctrl.RuntimePath, ""
	}

	if ctrl.FileOwner != nil {
		dir.Owner = *ctrl.FileOwner
	}

	return dir
}

// ensureRunning leaves a loaded service as it is, also when it was stopped: an operator who stops it
// with `talosctl service metricsd stop` keeps it stopped, as with other services.
func (ctrl *NodeMetricsController) ensureRunning(logger *zap.Logger, desired *services.Metricsd) error {
	if _, _, err := ctrl.V1Alpha1Services.IsRunning(constants.MetricsdServiceID); err == nil {
		return nil
	}

	if ids := ctrl.V1Alpha1Services.Load(desired); len(ids) == 0 {
		// the node is shutting down and does not accept new services
		return nil
	}

	logger.Info("starting the node metrics service",
		zap.Stringers("listen", desired.ListenAddresses), zap.Stringers("allow", desired.AllowedSubnets),
		zap.Bool("tls", desired.TLS), zap.Bool("client_certificates", desired.ClientCA != ""))

	if err := ctrl.V1Alpha1Services.Start(constants.MetricsdServiceID); err != nil {
		return fmt.Errorf("error starting the node metrics service: %w", err)
	}

	return nil
}
