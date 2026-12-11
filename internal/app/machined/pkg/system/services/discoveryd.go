// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package services

import (
	"context"
	"net"
	"path/filepath"
	"strconv"
	"time"

	"github.com/containerd/containerd/v2/pkg/cap"
	"github.com/containerd/containerd/v2/pkg/oci"
	"github.com/opencontainers/runtime-spec/specs-go"
	"github.com/siderolabs/go-debug"

	"github.com/siderolabs/talos/internal/app/machined/pkg/runtime"
	"github.com/siderolabs/talos/internal/app/machined/pkg/system"
	"github.com/siderolabs/talos/internal/app/machined/pkg/system/events"
	"github.com/siderolabs/talos/internal/app/machined/pkg/system/health"
	"github.com/siderolabs/talos/internal/app/machined/pkg/system/runner"
	"github.com/siderolabs/talos/internal/app/machined/pkg/system/runner/containerd"
	"github.com/siderolabs/talos/internal/app/machined/pkg/system/runner/restart"
	"github.com/siderolabs/talos/internal/pkg/environment"
	"github.com/siderolabs/talos/internal/pkg/selinux/selabel"
	"github.com/siderolabs/talos/pkg/conditions"
	"github.com/siderolabs/talos/pkg/machinery/constants"
	"github.com/siderolabs/talos/pkg/machinery/fipsmode"
	"github.com/siderolabs/talos/pkg/machinery/resources/network"
	timeresource "github.com/siderolabs/talos/pkg/machinery/resources/time"
)

var (
	_ system.HealthcheckedService  = (*Discoveryd)(nil)
	_ system.APIRestartableService = (*Discoveryd)(nil)
)

// Discoveryd runs the in-cluster discovery service on a control plane node.
//
// The service is started and stopped by the cluster.DiscoverydController, which also
// writes the certificate and key that discoveryd reads into constants.DiscoverydRuntimePath.
type Discoveryd struct {
	// ClusterID is the only cluster the service accepts.
	ClusterID string
}

// ID implements the Service interface.
func (d *Discoveryd) ID(runtime.Runtime) string {
	return constants.DiscoverydServiceID
}

// PreFunc implements the Service interface.
func (d *Discoveryd) PreFunc(_ context.Context, r runtime.Runtime) error {
	return prepareRootfs(d.ID(r))
}

// PostFunc implements the Service interface.
func (d *Discoveryd) PostFunc(runtime.Runtime, events.ServiceState) error {
	return nil
}

// Condition implements the Service interface.
func (d *Discoveryd) Condition(r runtime.Runtime) conditions.Condition {
	return conditions.WaitForAll(
		// the certificate is valid from the time it was issued, so a clock that jumps later
		// would make clients reject it
		timeresource.NewSyncCondition(r.State().V1Alpha2().Resources()),
		network.NewReadyCondition(r.State().V1Alpha2().Resources(), network.AddressReady, network.HostnameReady),
	)
}

// DependsOn implements the Service interface.
func (d *Discoveryd) DependsOn(runtime.Runtime) []string {
	return []string{"containerd"}
}

// Volumes implements the Service interface.
func (d *Discoveryd) Volumes(runtime.Runtime) []string {
	return []string{"/var/lib", constants.DiscoverydDataPath}
}

// Runner implements the Service interface.
func (d *Discoveryd) Runner(r runtime.Runtime) (runner.Runner, error) {
	args := runner.Args{
		ID:          d.ID(r),
		ProcessArgs: []string{"/discoveryd", "--cluster-id=" + d.ClusterID},
	}

	mounts := []specs.Mount{
		{Type: "bind", Destination: constants.DiscoverydRuntimePath, Source: constants.DiscoverydRuntimePath, Options: []string{"rbind", "ro"}},
		{Type: "bind", Destination: constants.DiscoverydDataPath, Source: constants.DiscoverydDataPath, Options: []string{"rbind", "rw"}},
		{Type: "bind", Destination: "/discoveryd", Source: "/sbin/init", Options: []string{"bind", "ro"}},
	}

	mounts = bindMountContainerMarker(mounts)

	env := environment.Get(r.Config())
	env = append(env, constants.EnvDiscoverydGomemlimit())

	if debug.RaceEnabled {
		env = append(env, constants.EnvGoraceHaltOnError)
	}

	if fipsmode.Strict() {
		env = append(env, constants.EnvFIPS140ModeStrict)
	}

	return restart.New(
		containerd.NewRunner(
			r.Config().Debug(),
			&args,
			runner.WithLoggingManager(r.Logging()),
			runner.WithContainerdAddress(constants.SystemContainerdAddress),
			runner.WithEnv(env),
			runner.WithCgroupPath(constants.CgroupDiscoveryd),
			runner.WithGracefulShutdownTimeout(15*time.Second),
			runner.WithSelinuxLabel(selabel.Discoveryd()),
			runner.WithOCISpecOpts(
				oci.WithDroppedCapabilities(cap.Known()),
				oci.WithHostNamespace(specs.NetworkNamespace),
				oci.WithMounts(mounts),
				oci.WithRootFSPath(filepath.Join(constants.SystemLibexecPath, d.ID(r))),
				oci.WithRootFSReadonly(),
				oci.WithUIDGID(constants.DiscoverydUserID, constants.DiscoverydUserID),
			),
			runner.WithOOMScoreAdj(-998),
		),
		restart.WithType(restart.Forever),
	), nil
}

// HealthFunc implements the HealthcheckedService interface.
func (d *Discoveryd) HealthFunc(runtime.Runtime) health.Check {
	return func(ctx context.Context) error {
		var dialer net.Dialer

		conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(constants.DiscoveryServicePort)))
		if err != nil {
			return err
		}

		return conn.Close()
	}
}

// HealthSettings implements the HealthcheckedService interface.
func (d *Discoveryd) HealthSettings(runtime.Runtime) *health.Settings {
	return &health.DefaultSettings
}

// APIRestartAllowed implements APIRestartableService.
//
// A restart keeps the state, because discoveryd restores it from its snapshot.
func (d *Discoveryd) APIRestartAllowed(runtime.Runtime) bool {
	return true
}
