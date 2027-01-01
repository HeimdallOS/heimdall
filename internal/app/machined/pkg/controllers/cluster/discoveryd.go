// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package cluster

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
	"github.com/siderolabs/talos/pkg/machinery/resources/cluster"
	"github.com/siderolabs/talos/pkg/machinery/resources/config"
	"github.com/siderolabs/talos/pkg/machinery/resources/secrets"
)

// DiscoverydServiceManager is the part of the v1alpha1 service subsystem that the
// DiscoverydController uses.
type DiscoverydServiceManager interface {
	IsRunning(id string) (system.Service, bool, error)
	Load(services ...system.Service) []string
	Start(serviceIDs ...string) error
	Unload(ctx context.Context, serviceIDs ...string) error
}

// DiscoverydController runs the in-cluster discovery service (discoveryd) on control plane nodes.
//
// The service runs when the node is a control plane node and one of its discovery service
// endpoints is the in-cluster endpoint, the host of the cluster endpoint on
// constants.DiscoveryServicePort. The controller writes the certificate and key from the
// DiscoveryServiceCertificates resource into constants.DiscoverydRuntimePath, which
// discoveryd reads; discoveryd picks up a renewed certificate without a restart.
type DiscoverydController struct {
	V1Alpha1Services DiscoverydServiceManager

	// RuntimePath overrides constants.DiscoverydRuntimePath in tests. The SELinux label is set
	// only on the default path.
	RuntimePath string
	// FileOwner overrides constants.DiscoverydUserID in tests; -1 keeps the owner.
	FileOwner *int
}

// Name implements controller.Controller interface.
func (ctrl *DiscoverydController) Name() string {
	return "cluster.DiscoverydController"
}

// Inputs implements controller.Controller interface.
func (ctrl *DiscoverydController) Inputs() []controller.Input {
	return []controller.Input{
		{
			Namespace: config.NamespaceName,
			Type:      config.MachineTypeType,
			ID:        optional.Some(config.MachineTypeID),
			Kind:      controller.InputWeak,
		},
		{
			Namespace: config.NamespaceName,
			Type:      config.MachineConfigType,
			ID:        optional.Some(config.ActiveID),
			Kind:      controller.InputWeak,
		},
		{
			Namespace: config.NamespaceName,
			Type:      cluster.ConfigType,
			ID:        optional.Some(cluster.ConfigID),
			Kind:      controller.InputWeak,
		},
		{
			Namespace: secrets.NamespaceName,
			Type:      secrets.DiscoveryServiceType,
			ID:        optional.Some(secrets.DiscoveryServiceID),
			Kind:      controller.InputWeak,
		},
	}
}

// Outputs implements controller.Controller interface.
func (ctrl *DiscoverydController) Outputs() []controller.Output {
	return nil
}

// Run implements controller.Controller interface.
func (ctrl *DiscoverydController) Run(ctx context.Context, r controller.Runtime, logger *zap.Logger) error {
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-r.EventCh():
		}

		if err := ctrl.reconcile(ctx, r, logger); err != nil {
			return err
		}

		r.ResetRestartBackoff()
	}
}

func (ctrl *DiscoverydController) runtimeDir() servicefiles.Dir {
	dir := servicefiles.Dir{
		Path:  constants.DiscoverydRuntimePath,
		Owner: constants.DiscoverydUserID,
		Label: selabel.DiscoverydRuntime(),
	}

	if ctrl.RuntimePath != "" {
		dir.Path, dir.Label = ctrl.RuntimePath, ""
	}

	if ctrl.FileOwner != nil {
		dir.Owner = *ctrl.FileOwner
	}

	return dir
}

// desiredClusterID returns the cluster ID that discoveryd should serve, or an empty string
// if discoveryd should not run on this node.
func (ctrl *DiscoverydController) desiredClusterID(ctx context.Context, r controller.Reader) (string, error) {
	machineType, err := safe.ReaderGetByID[*config.MachineType](ctx, r, config.MachineTypeID)
	if err != nil {
		if state.IsNotFoundError(err) {
			return "", nil
		}

		return "", fmt.Errorf("error getting machine type: %w", err)
	}

	if !machineType.MachineType().IsControlPlane() {
		return "", nil
	}

	machineConfig, err := safe.ReaderGetByID[*config.MachineConfig](ctx, r, config.ActiveID)
	if err != nil {
		if state.IsNotFoundError(err) {
			return "", nil
		}

		return "", fmt.Errorf("error getting machine config: %w", err)
	}

	clusterConfig, err := safe.ReaderGetByID[*cluster.Config](ctx, r, cluster.ConfigID)
	if err != nil {
		if state.IsNotFoundError(err) {
			return "", nil
		}

		return "", fmt.Errorf("error getting discovery config: %w", err)
	}

	if !usesInClusterDiscovery(clusterConfig.TypedSpec().ServiceEndpoints, inClusterEndpoint(machineConfig.Config())) {
		return "", nil
	}

	return clusterConfig.TypedSpec().ServiceClusterID, nil
}

func (ctrl *DiscoverydController) reconcile(ctx context.Context, r controller.Runtime, logger *zap.Logger) error {
	clusterID, err := ctrl.desiredClusterID(ctx, r)
	if err != nil {
		return err
	}

	if clusterID == "" {
		return ctrl.teardown(ctx, logger)
	}

	certs, err := safe.ReaderGetByID[*secrets.DiscoveryService](ctx, r, secrets.DiscoveryServiceID)
	if err != nil {
		if state.IsNotFoundError(err) {
			// the certificate is not issued yet; the controller runs again when it is
			return nil
		}

		return fmt.Errorf("error getting the discovery service certificate: %w", err)
	}

	server := certs.TypedSpec().Server
	if server == nil || len(server.Crt) == 0 || len(server.Key) == 0 {
		return nil
	}

	if err := ctrl.writeCertificate(server.Crt, server.Key); err != nil {
		return err
	}

	return ctrl.ensureRunning(ctx, logger, clusterID)
}

// writeCertificate writes the certificate and key of discoveryd.
func (ctrl *DiscoverydController) writeCertificate(crt, key []byte) error {
	// The key goes first: discoveryd loads the pair when the certificate changes, and keeps
	// serving the previous pair until both files match.
	if err := ctrl.runtimeDir().Write(
		servicefiles.File{Name: constants.DiscoverydKeyFilename, Contents: key},
		servicefiles.File{Name: constants.DiscoverydCertFilename, Contents: crt},
	); err != nil {
		return fmt.Errorf("error writing the discovery service certificate: %w", err)
	}

	return nil
}

// ensureRunning starts discoveryd for the cluster ID unless it is already loaded for it.
//
// A loaded service is left as it is, also when it was stopped: an operator who stops it with
// `talosctl service discoveryd stop` keeps it stopped, as with other services.
func (ctrl *DiscoverydController) ensureRunning(ctx context.Context, logger *zap.Logger, clusterID string) error {
	svc, _, err := ctrl.V1Alpha1Services.IsRunning(constants.DiscoverydServiceID)
	if err == nil {
		if loaded, ok := svc.(*services.Discoveryd); ok && loaded.ClusterID == clusterID {
			return nil
		}

		logger.Info("restarting the discovery service for a new cluster ID")

		if err = ctrl.V1Alpha1Services.Unload(ctx, constants.DiscoverydServiceID); err != nil {
			return fmt.Errorf("error stopping the discovery service: %w", err)
		}
	}

	ids := ctrl.V1Alpha1Services.Load(&services.Discoveryd{ClusterID: clusterID})
	if len(ids) == 0 {
		// the node is shutting down and does not accept new services
		return nil
	}

	logger.Info("starting the in-cluster discovery service")

	if err = ctrl.V1Alpha1Services.Start(constants.DiscoverydServiceID); err != nil {
		return fmt.Errorf("error starting the discovery service: %w", err)
	}

	return nil
}

// teardown stops discoveryd and removes its certificate and key.
func (ctrl *DiscoverydController) teardown(ctx context.Context, logger *zap.Logger) error {
	if _, _, err := ctrl.V1Alpha1Services.IsRunning(constants.DiscoverydServiceID); err == nil {
		logger.Info("stopping the in-cluster discovery service")

		if err = ctrl.V1Alpha1Services.Unload(ctx, constants.DiscoverydServiceID); err != nil {
			return fmt.Errorf("error stopping the discovery service: %w", err)
		}
	}

	if err := ctrl.runtimeDir().Remove(); err != nil {
		return fmt.Errorf("error removing the discovery service certificate: %w", err)
	}

	return nil
}
