// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package services

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"

	"github.com/cosi-project/runtime/pkg/state"
	"go.uber.org/zap/zapcore"
	"google.golang.org/protobuf/types/known/emptypb"

	v1alpha1server "github.com/siderolabs/talos/internal/app/machined/internal/server/v1alpha1"
	"github.com/siderolabs/talos/internal/app/machined/pkg/runtime"
	"github.com/siderolabs/talos/internal/app/machined/pkg/system/events"
	"github.com/siderolabs/talos/internal/app/machined/pkg/system/health"
	"github.com/siderolabs/talos/internal/app/machined/pkg/system/runner"
	"github.com/siderolabs/talos/internal/app/machined/pkg/system/runner/goroutine"
	"github.com/siderolabs/talos/internal/app/machined/pkg/system/runner/restart"
	"github.com/siderolabs/talos/internal/app/nodeapi"
	"github.com/siderolabs/talos/internal/pkg/etcd"
	"github.com/siderolabs/talos/pkg/conditions"
	"github.com/siderolabs/talos/pkg/logging"
	machineapi "github.com/siderolabs/talos/pkg/machinery/api/machine"
)

// NodeAPIServiceID is the ID of the nodeapi service.
const NodeAPIServiceID = "nodeapi"

// NodeAPI serves the node.heimdallos.dev API group, which lets kubectl manage the node.
//
// It runs inside machined, like the machined service, and performs actions through the same
// handlers as the node API, so a reboot or a reset requested through it behaves exactly like
// one requested through apid.
type NodeAPI struct {
	Controller runtime.Controller
}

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
	return nil
}

// DependsOn implements the Service interface.
func (n *NodeAPI) DependsOn(runtime.Runtime) []string {
	return nil
}

// Volumes implements the Service interface.
func (n *NodeAPI) Volumes(runtime.Runtime) []string {
	return nil
}

// Runner implements the Service interface.
func (n *NodeAPI) Runner(r runtime.Runtime) (runner.Runner, error) {
	main := func(ctx context.Context, r runtime.Runtime, logWriter io.Writer) error {
		logger := logging.ZapLogger(
			logging.NewLogDestination(logWriter, zapcore.DebugLevel, logging.WithColoredLevels()),
		).With(logging.Component(NodeAPIServiceID))

		machine := &nodeAPIMachine{
			runtime: r,
			server: &v1alpha1server.Server{
				Controller:    n.Controller,
				Logger:        logger,
				ConsoleLogger: logger,
				ShutdownCtx:   ctx,
			},
		}

		return nodeapi.NewServer(machine, logger).Run(ctx)
	}

	return restart.New(
		goroutine.NewRunner(r, NodeAPIServiceID, main, runner.WithLoggingManager(r.Logging())),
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

// nodeAPIMachine gives nodeapi the node: its COSI state, its services and logs, and the node API
// handlers for actions.
type nodeAPIMachine struct {
	runtime runtime.Runtime
	server  *v1alpha1server.Server
}

// Resources returns the COSI state of the node.
func (m *nodeAPIMachine) Resources() state.State {
	return m.runtime.State().V1Alpha2().Resources()
}

// Services returns the system services of the node and their state.
func (m *nodeAPIMachine) Services(ctx context.Context) ([]*machineapi.ServiceInfo, error) {
	resp, err := m.server.ServiceList(ctx, &emptypb.Empty{})
	if err != nil {
		return nil, fmt.Errorf("listing services: %w", err)
	}

	if len(resp.GetMessages()) == 0 {
		return nil, nil
	}

	return resp.GetMessages()[0].GetServices(), nil
}

// ServiceLog opens the log of a service; tailLines below zero reads the whole log.
func (m *nodeAPIMachine) ServiceLog(id string, follow bool, tailLines int) (io.ReadCloser, error) {
	var options []runtime.LogOption

	if tailLines >= 0 {
		options = append(options, runtime.WithTailLines(tailLines))
	}

	if follow {
		options = append(options, runtime.WithFollow())
	}

	reader, err := m.runtime.Logging().ServiceLog(id).Reader(options...)
	if err != nil {
		return nil, fmt.Errorf("opening the log of service %s: %w", id, err)
	}

	return reader, nil
}

// EtcdMembers returns the members of the etcd cluster, through the node API handler.
func (m *nodeAPIMachine) EtcdMembers(ctx context.Context) ([]*machineapi.EtcdMember, error) {
	resp, err := m.server.EtcdMemberList(ctx, &machineapi.EtcdMemberListRequest{})
	if err != nil {
		return nil, fmt.Errorf("listing etcd members: %w", err)
	}

	if len(resp.GetMessages()) == 0 {
		return nil, errors.New("etcd returned no member list")
	}

	return resp.GetMessages()[0].GetMembers(), nil
}

// EtcdMemberStatus asks the etcd member at the client URL for its status, through
// a client with the credentials of the etcd member on this node.
func (m *nodeAPIMachine) EtcdMemberStatus(ctx context.Context, clientURL string) error {
	client, err := etcd.NewLocalClient(ctx)
	if err != nil {
		return fmt.Errorf("connecting to the local etcd member: %w", err)
	}

	defer client.Close() //nolint:errcheck

	resp, err := client.Status(ctx, clientURL)
	if err != nil {
		return fmt.Errorf("reading etcd member status at %s: %w", clientURL, err)
	}

	if len(resp.Errors) > 0 {
		return errors.New(strings.Join(resp.Errors, "; "))
	}

	return nil
}

// Reboot reboots the node through the node API handler and returns the ID of the action.
func (m *nodeAPIMachine) Reboot(ctx context.Context, req *machineapi.RebootRequest) (string, error) {
	resp, err := m.server.Reboot(ctx, req)
	if err != nil {
		return "", fmt.Errorf("rebooting: %w", err)
	}

	return firstActorID(resp.GetMessages()), nil
}

// Reset resets the node through the node API handler and returns the ID of the action.
func (m *nodeAPIMachine) Reset(ctx context.Context, req *machineapi.ResetRequest) (string, error) {
	resp, err := m.server.Reset(ctx, req)
	if err != nil {
		return "", fmt.Errorf("resetting: %w", err)
	}

	return firstActorID(resp.GetMessages()), nil
}

func firstActorID[T interface{ GetActorId() string }](messages []T) string {
	if len(messages) == 0 {
		return ""
	}

	return messages[0].GetActorId()
}

var _ nodeapi.Machine = (*nodeAPIMachine)(nil)
