// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package services

import (
	"context"
	"errors"
	"io"
	"log"
	"net"
	"strconv"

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
			return err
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

func (m *nodeAPIMachine) Resources() state.State {
	return m.runtime.State().V1Alpha2().Resources()
}

func (m *nodeAPIMachine) Services(ctx context.Context) ([]*machineapi.ServiceInfo, error) {
	resp, err := m.server.ServiceList(ctx, &emptypb.Empty{})
	if err != nil {
		return nil, err
	}

	if len(resp.GetMessages()) == 0 {
		return nil, nil
	}

	return resp.GetMessages()[0].GetServices(), nil
}

func (m *nodeAPIMachine) ServiceLog(id string, follow bool, tailLines int) (io.ReadCloser, error) {
	var options []runtime.LogOption

	if tailLines >= 0 {
		options = append(options, runtime.WithTailLines(tailLines))
	}

	if follow {
		options = append(options, runtime.WithFollow())
	}

	return m.runtime.Logging().ServiceLog(id).Reader(options...)
}

func (m *nodeAPIMachine) EtcdMembers(ctx context.Context) ([]*machineapi.EtcdMember, error) {
	resp, err := m.server.EtcdMemberList(ctx, &machineapi.EtcdMemberListRequest{})
	if err != nil {
		return nil, err
	}

	if len(resp.GetMessages()) == 0 {
		return nil, errors.New("etcd returned no member list")
	}

	return resp.GetMessages()[0].GetMembers(), nil
}

func (m *nodeAPIMachine) Reboot(ctx context.Context, req *machineapi.RebootRequest) (string, error) {
	resp, err := m.server.Reboot(ctx, req)
	if err != nil {
		return "", err
	}

	log.Printf("reboot requested through %s", nodeapi.GroupVersion)

	return firstActorID(resp.GetMessages()), nil
}

func (m *nodeAPIMachine) Reset(ctx context.Context, req *machineapi.ResetRequest) (string, error) {
	resp, err := m.server.Reset(ctx, req)
	if err != nil {
		return "", err
	}

	log.Printf("reset requested through %s", nodeapi.GroupVersion)

	return firstActorID(resp.GetMessages()), nil
}

func firstActorID[T interface{ GetActorId() string }](messages []T) string {
	if len(messages) == 0 {
		return ""
	}

	return messages[0].GetActorId()
}

var _ nodeapi.Machine = (*nodeAPIMachine)(nil)
