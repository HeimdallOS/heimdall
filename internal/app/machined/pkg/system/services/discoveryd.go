// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package services

import (
	"context"
	"fmt"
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

	return restart.New(
		containerd.NewRunner(r.Config().Debug(), &args, d.runnerOptions(r)...),
		restart.WithType(restart.Forever),
	), nil
}

// runnerOptions runs discoveryd like the other system daemons: in its own cgroup, with
// its own SELinux label and a container spec from containerSpec.
func (d *Discoveryd) runnerOptions(r runtime.Runtime) []runner.Option {
	return []runner.Option{
		runner.WithLoggingManager(r.Logging()),
		runner.WithContainerdAddress(constants.SystemContainerdAddress),
		runner.WithEnv(d.environment(r)),
		runner.WithCgroupPath(constants.CgroupDiscoveryd),
		runner.WithGracefulShutdownTimeout(15 * time.Second),
		runner.WithSelinuxLabel(selabel.Discoveryd()),
		runner.WithOCISpecOpts(d.containerSpec(r)...),
		runner.WithOOMScoreAdj(-998),
	}
}

// containerSpec gives discoveryd the host network, a read-only root file system, no
// capabilities and its own user, with the certificate directory mounted read-only and
// the snapshot directory writable.
func (d *Discoveryd) containerSpec(r runtime.Runtime) []oci.SpecOpts {
	mounts := []specs.Mount{
		{Type: "bind", Destination: constants.DiscoverydRuntimePath, Source: constants.DiscoverydRuntimePath, Options: []string{"rbind", "ro"}},
		{Type: "bind", Destination: constants.DiscoverydDataPath, Source: constants.DiscoverydDataPath, Options: []string{"rbind", "rw"}},
		{Type: "bind", Destination: "/discoveryd", Source: "/sbin/init", Options: []string{"bind", "ro"}},
	}

	return []oci.SpecOpts{
		oci.WithDroppedCapabilities(cap.Known()),
		oci.WithHostNamespace(specs.NetworkNamespace),
		oci.WithMounts(bindMountContainerMarker(mounts)),
		oci.WithRootFSPath(filepath.Join(constants.SystemLibexecPath, d.ID(r))),
		oci.WithRootFSReadonly(),
		oci.WithUIDGID(constants.DiscoverydUserID, constants.DiscoverydUserID),
	}
}

func (d *Discoveryd) environment(r runtime.Runtime) []string {
	env := environment.Get(r.Config())
	env = append(env, constants.EnvDiscoverydGomemlimit())

	if debug.RaceEnabled {
		env = append(env, constants.EnvGoraceHaltOnError)
	}

	if fipsmode.Strict() {
		env = append(env, constants.EnvFIPS140ModeStrict)
	}

	return env
}

// HealthFunc implements the HealthcheckedService interface.
func (d *Discoveryd) HealthFunc(runtime.Runtime) health.Check {
	return func(ctx context.Context) error {
		var dialer net.Dialer

		address := net.JoinHostPort("127.0.0.1", strconv.Itoa(constants.DiscoveryServicePort))

		conn, err := dialer.DialContext(ctx, "tcp", address)
		if err != nil {
			return fmt.Errorf("connecting to discoveryd at %s: %w", address, err)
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
