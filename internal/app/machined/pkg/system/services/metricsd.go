// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package services

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"slices"

	"github.com/siderolabs/talos/internal/app/machined/pkg/runtime"
	"github.com/siderolabs/talos/internal/app/machined/pkg/system/events"
	"github.com/siderolabs/talos/internal/app/machined/pkg/system/health"
	"github.com/siderolabs/talos/internal/app/machined/pkg/system/runner"
	"github.com/siderolabs/talos/internal/app/machined/pkg/system/runner/process"
	"github.com/siderolabs/talos/internal/app/machined/pkg/system/runner/restart"
	"github.com/siderolabs/talos/internal/pkg/capability"
	"github.com/siderolabs/talos/internal/pkg/selinux/selabel"
	"github.com/siderolabs/talos/pkg/conditions"
	"github.com/siderolabs/talos/pkg/machinery/constants"
	"github.com/siderolabs/talos/pkg/machinery/resources/network"
)

// Metricsd serves the operating system metrics of the node to Prometheus.
//
// The service is started and stopped by the runtime.NodeMetricsController. It runs as a process of its
// own, started from the init binary like nodeapi, with a user of its own and without capabilities.
type Metricsd struct {
	// ListenAddresses are the addresses to serve on.
	ListenAddresses []netip.AddrPort
	// AllowedSubnets are the subnets that may connect.
	AllowedSubnets []netip.Prefix
	// TLS makes it serve HTTPS with the certificate in constants.MetricsdRuntimePath.
	TLS bool
	// ClientCA is the CA of the clients. It is in the same directory; a change needs a restart.
	ClientCA string
}

// Equal tells whether both services have the same settings.
func (m *Metricsd) Equal(other *Metricsd) bool {
	return slices.Equal(m.ListenAddresses, other.ListenAddresses) &&
		slices.Equal(m.AllowedSubnets, other.AllowedSubnets) &&
		m.TLS == other.TLS && m.ClientCA == other.ClientCA
}

// ID implements the Service interface.
func (m *Metricsd) ID(runtime.Runtime) string {
	return constants.MetricsdServiceID
}

// PreFunc implements the Service interface.
func (m *Metricsd) PreFunc(context.Context, runtime.Runtime) error {
	return nil
}

// PostFunc implements the Service interface.
func (m *Metricsd) PostFunc(runtime.Runtime, events.ServiceState) error {
	return nil
}

// Condition implements the Service interface.
func (m *Metricsd) Condition(r runtime.Runtime) conditions.Condition {
	return conditions.WaitForAll(
		conditions.WaitForFileToExist(constants.MachineSocketPath),
		// it may listen on an address that the node gets from DHCP
		network.NewReadyCondition(r.State().V1Alpha2().Resources(), network.AddressReady),
	)
}

// DependsOn implements the Service interface.
func (m *Metricsd) DependsOn(runtime.Runtime) []string {
	return []string{machinedServiceID}
}

// Volumes implements the Service interface.
func (m *Metricsd) Volumes(runtime.Runtime) []string {
	return nil
}

// Runner implements the Service interface.
func (m *Metricsd) Runner(r runtime.Runtime) (runner.Runner, error) {
	return restart.New(
		process.NewRunner(
			false, &runner.Args{
				ID:          constants.MetricsdServiceID,
				ProcessArgs: m.processArgs(),
			},
			runner.WithLoggingManager(r.Logging()),
			runner.WithEnv([]string{constants.EnvMetricsdGomemlimit()}),
			runner.WithOOMScoreAdj(-400),
			runner.WithDroppedCapabilities(capability.AllCapabilitiesSetLowercase()),
			runner.WithUID(constants.MetricsdUserID),
			runner.WithGID(constants.MachineSocketGroupID),
			runner.WithSelinuxLabel(selabel.Metricsd()),
			runner.WithCgroupPath(constants.CgroupMetricsd),
		),
		restart.WithType(restart.Forever),
	), nil
}

func (m *Metricsd) processArgs() []string {
	args := make([]string, 0, 3+len(m.ListenAddresses)+len(m.AllowedSubnets))
	args = append(args, "/usr/bin/"+constants.MetricsdServiceID)

	for _, address := range m.ListenAddresses {
		args = append(args, "--listen="+address.String())
	}

	for _, subnet := range m.AllowedSubnets {
		args = append(args, "--allow="+subnet.String())
	}

	if m.TLS {
		args = append(args, "--tls")
	}

	if m.ClientCA != "" {
		args = append(args, "--client-ca")
	}

	return args
}

// HealthFunc implements the HealthcheckedService interface.
//
// It only connects. When the node itself is not in an allowed subnet, metricsd closes the connection
// right away, which still shows that it runs.
func (m *Metricsd) HealthFunc(runtime.Runtime) health.Check {
	return func(ctx context.Context) error {
		for _, address := range m.ListenAddresses {
			if err := checkListener(ctx, address); err != nil {
				return err
			}
		}

		return nil
	}
}

func checkListener(ctx context.Context, address netip.AddrPort) error {
	if address.Addr().IsUnspecified() {
		loopback := netip.IPv6Loopback()
		if address.Addr().Is4() {
			loopback = netip.AddrFrom4([4]byte{127, 0, 0, 1})
		}

		address = netip.AddrPortFrom(loopback, address.Port())
	}

	var d net.Dialer

	conn, err := d.DialContext(ctx, "tcp", address.String())
	if err != nil {
		return fmt.Errorf("connecting to metricsd: %w", err)
	}

	conn.Close() //nolint:errcheck

	return nil
}

// HealthSettings implements the HealthcheckedService interface.
func (m *Metricsd) HealthSettings(runtime.Runtime) *health.Settings {
	return &health.DefaultSettings
}

// APIRestartAllowed implements APIRestartableService.
func (m *Metricsd) APIRestartAllowed(runtime.Runtime) bool {
	return true
}
