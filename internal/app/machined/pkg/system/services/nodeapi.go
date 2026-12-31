// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package services

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"time"

	"github.com/siderolabs/talos/internal/app/machined/pkg/runtime"
	"github.com/siderolabs/talos/internal/app/machined/pkg/system/events"
	"github.com/siderolabs/talos/internal/app/machined/pkg/system/health"
	"github.com/siderolabs/talos/internal/app/machined/pkg/system/runner"
	"github.com/siderolabs/talos/internal/app/machined/pkg/system/runner/process"
	"github.com/siderolabs/talos/internal/app/machined/pkg/system/runner/restart"
	"github.com/siderolabs/talos/internal/app/nodeapi"
	"github.com/siderolabs/talos/internal/pkg/capability"
	"github.com/siderolabs/talos/internal/pkg/selinux/selabel"
	"github.com/siderolabs/talos/pkg/conditions"
	"github.com/siderolabs/talos/pkg/machinery/constants"
)

// NodeAPIServiceID is the ID of the nodeapi service.
const NodeAPIServiceID = nodeapi.ServiceID

// NodeAPI serves the node.heimdallos.dev API group, which lets kubectl manage the node.
//
// It runs as a process of its own, started from the init binary like the dashboard, and reaches
// the node through machined's local socket. A server that faces the network stays out of PID 1:
// it has its own cgroup and memory limit, and machined restarts it when it exits.
type NodeAPI struct{}

// ID implements the Service interface.
func (n *NodeAPI) ID(runtime.Runtime) string {
	return NodeAPIServiceID
}

// PreFunc implements the Service interface.
func (n *NodeAPI) PreFunc(context.Context, runtime.Runtime) error {
	return nil
}

// PostFunc implements the Service interface.
func (n *NodeAPI) PostFunc(runtime.Runtime, events.ServiceState) error {
	return nil
}

// Condition implements the Service interface.
func (n *NodeAPI) Condition(runtime.Runtime) conditions.Condition {
	return conditions.WaitForFileToExist(constants.MachineSocketPath)
}

// DependsOn implements the Service interface.
func (n *NodeAPI) DependsOn(runtime.Runtime) []string {
	return []string{machinedServiceID}
}

// Volumes implements the Service interface.
func (n *NodeAPI) Volumes(runtime.Runtime) []string {
	return nil
}

// Runner implements the Service interface.
//
// It runs as a user of its own, without capabilities, in the group that may connect to machined. The
// group matters as much as the user: the socket of the system containerd is open to the root group,
// and whoever can use that socket controls the node.
func (n *NodeAPI) Runner(r runtime.Runtime) (runner.Runner, error) {
	return restart.New(
		process.NewRunner(
			false, &runner.Args{
				ID:          NodeAPIServiceID,
				ProcessArgs: []string{"/usr/bin/" + NodeAPIServiceID},
			},
			runner.WithLoggingManager(r.Logging()),
			runner.WithEnv([]string{constants.EnvNodeAPIGomemlimit()}),
			runner.WithOOMScoreAdj(-400),
			runner.WithDroppedCapabilities(capability.AllCapabilitiesSetLowercase()),
			runner.WithUID(constants.NodeAPIUserID),
			runner.WithGID(constants.MachineSocketGroupID),
			runner.WithSelinuxLabel(selabel.NodeAPI()),
			runner.WithCgroupPath(constants.CgroupNodeAPI),
			// nodeapi records a Kubernetes upgrade it runs as Failed and releases its lock
			// before it exits; the default of ten seconds is too short for that
			runner.WithGracefulShutdownTimeout(nodeapi.ShutdownTimeout+10*time.Second),
		),
		restart.WithType(restart.Forever),
	), nil
}

// HealthFunc implements the HealthcheckedService interface.
func (n *NodeAPI) HealthFunc(runtime.Runtime) health.Check {
	return func(ctx context.Context) error {
		var d net.Dialer

		conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(nodeapi.Port)))
		if err != nil {
			return fmt.Errorf("connecting to nodeapi: %w", err)
		}

		return conn.Close()
	}
}

// HealthSettings implements the HealthcheckedService interface.
func (n *NodeAPI) HealthSettings(runtime.Runtime) *health.Settings {
	return &health.DefaultSettings
}
