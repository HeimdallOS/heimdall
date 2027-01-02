// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package services_test

import (
	"io"
	"net"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/cosi-project/runtime/pkg/safe"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	"github.com/siderolabs/talos/internal/app/machined/pkg/system/services"
	"github.com/siderolabs/talos/internal/app/nodeapi"
	diagnosticsapi "github.com/siderolabs/talos/pkg/machinery/api/heimdall/diagnostics"
	"github.com/siderolabs/talos/pkg/machinery/client"
	"github.com/siderolabs/talos/pkg/machinery/resources/network"
	"github.com/siderolabs/talos/pkg/machinery/role"
)

// TestNodeAPIMethods lists what nodeapi may ask of machined. nodeapi faces the network, so a new
// method in this list needs a reason.
func TestNodeAPIMethods(t *testing.T) {
	t.Parallel()

	var allowed []string

	for method, roles := range services.AuthorizationRules {
		if roles.Includes(role.NodeAPI) {
			allowed = append(allowed, method)
		}
	}

	assert.ElementsMatch(t, []string{
		"/cosi.resource.State/Get",
		"/cosi.resource.State/List",
		"/heimdall.diagnostics.Diagnostics/Ping",
		"/heimdall.diagnostics.Diagnostics/Resolve",
		"/heimdall.diagnostics.Diagnostics/Traceroute",
		"/machine.ImageService/List",
		"/machine.ImageService/Pull",
		"/machine.MachineService/Bootstrap",
		"/machine.MachineService/Dmesg",
		"/machine.MachineService/EtcdAlarmDisarm",
		"/machine.MachineService/EtcdDefragment",
		"/machine.MachineService/EtcdDowngradeCancel",
		"/machine.MachineService/EtcdDowngradeEnable",
		"/machine.MachineService/EtcdDowngradeValidate",
		"/machine.MachineService/EtcdForfeitLeadership",
		"/machine.MachineService/EtcdMemberList",
		"/machine.MachineService/EtcdRecover",
		"/machine.MachineService/EtcdRemoveMemberByID",
		"/machine.MachineService/EtcdSnapshot",
		"/machine.MachineService/Logs",
		"/machine.MachineService/PacketCapture",
		"/machine.MachineService/Reboot",
		"/machine.MachineService/Reset",
		"/machine.MachineService/ServiceList",
		"/machine.MachineService/Upgrade",
		"/storage.StorageService/BlockDeviceWipe",
	}, allowed)
}

func TestNodeAPIRoles(t *testing.T) {
	t.Parallel()

	assert.ElementsMatch(t, []string{string(role.NodeAPI), string(role.Reader)}, services.NodeAPIRoles.Strings())
}

func TestUsersCannotHaveTheNodeAPIRole(t *testing.T) {
	t.Parallel()

	assert.False(t, role.All.Includes(role.NodeAPI), "apid passes on every role in role.All")
}

// TestNodeAPICalls calls every method of nodeapi.Machine. The other tests of nodeapi use a
// fake machined, which allows everything.
func TestNodeAPICalls(t *testing.T) {
	t.Parallel()

	machined := &refusingMachined{}
	machine := nodeapi.NewMachine(machined.serve(t))

	_, err := safe.StateListAll[*network.LinkStatus](t.Context(), machine.Resources())
	require.Error(t, err)

	for name, method := range reflect.ValueOf(machine).Methods() {
		switch name.Name {
		case "Resources", "Diagnostics":
			// these return a client and don't call machined themselves
			continue
		case "SupportBundle":
			// this opens a connection of its own, as a reader
			continue
		}

		for _, result := range method.Call(arguments(t, method.Type())) {
			// a stream may return before machined has the call, so read it until machined refuses it
			if stream, ok := reflect.TypeAssert[io.ReadCloser](result); ok {
				_, err := io.Copy(io.Discard, stream)
				require.Error(t, err, name.Name)
				require.NoError(t, stream.Close(), name.Name)
			}
		}
	}

	callChecks(t, machine.Diagnostics())

	// the empty action above is none of them
	for _, action := range []string{"validate", "enable", "cancel"} {
		_, err := machine.EtcdDowngrade(t.Context(), action, "3.6")
		require.Error(t, err, action)
		assert.Contains(t, err.Error(), "refused", action)
	}

	for _, method := range machined.asked() {
		assert.True(t, services.AuthorizationRules[method].Includes(role.NodeAPI), "nodeapi calls %s, so its rule needs role.NodeAPI", method)
	}

	assert.Contains(t, machined.asked(), "/machine.MachineService/Reboot")
}

// callChecks runs the network checks that nodeapi offers. machined refuses a stream with its first
// message, so each of them is read once.
func callChecks(t *testing.T, checks diagnosticsapi.DiagnosticsClient) {
	t.Helper()

	ping, err := checks.Ping(t.Context(), &diagnosticsapi.PingRequest{})
	require.NoError(t, err)

	_, err = ping.Recv()
	require.Error(t, err)

	traceroute, err := checks.Traceroute(t.Context(), &diagnosticsapi.TracerouteRequest{})
	require.NoError(t, err)

	_, err = traceroute.Recv()
	require.Error(t, err)

	resolve, err := checks.Resolve(t.Context(), &diagnosticsapi.ResolveRequest{})
	require.NoError(t, err)

	_, err = resolve.Recv()
	require.Error(t, err)
}

// arguments returns the context of the test, something to read for an upload, and empty values for the
// other parameters.
func arguments(t *testing.T, method reflect.Type) []reflect.Value {
	t.Helper()

	values := []reflect.Value{reflect.ValueOf(t.Context())}

	for i := 1; i < method.NumIn(); i++ {
		switch parameter := method.In(i); {
		case parameter == reflect.TypeFor[io.Reader]():
			values = append(values, reflect.ValueOf(strings.NewReader("snapshot")))
		case parameter.Kind() == reflect.Pointer:
			values = append(values, reflect.New(parameter.Elem()))
		default:
			values = append(values, reflect.Zero(parameter))
		}
	}

	return values
}

// refusingMachined refuses every call and remembers its method.
type refusingMachined struct {
	mu      sync.Mutex
	methods []string
}

func (m *refusingMachined) asked() []string {
	m.mu.Lock()
	defer m.mu.Unlock()

	return m.methods
}

// serve returns a client of the server, which stops with the test.
func (m *refusingMachined) serve(t *testing.T) *client.Client {
	t.Helper()

	socket := filepath.Join(t.TempDir(), "socket")

	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "unix", socket)
	require.NoError(t, err)

	server := grpc.NewServer(grpc.UnknownServiceHandler(m.refuse))
	t.Cleanup(server.Stop)

	go server.Serve(listener) //nolint:errcheck // the calls fail if it does

	c, err := client.New(
		t.Context(),
		client.WithUnixSocket(socket),
		client.WithGRPCDialOptions(grpc.WithTransportCredentials(insecure.NewCredentials())),
	)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, c.Close()) })

	return c
}

func (m *refusingMachined) refuse(_ any, stream grpc.ServerStream) error {
	method, _ := grpc.MethodFromServerStream(stream)

	m.mu.Lock()
	defer m.mu.Unlock()

	m.methods = append(m.methods, method)

	return status.Error(codes.PermissionDenied, "refused")
}
