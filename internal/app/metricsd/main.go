// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package metricsd

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/prometheus/client_golang/prometheus"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"

	"github.com/siderolabs/talos/internal/app/metricsd/collector"
	"github.com/siderolabs/talos/pkg/grpc/middleware/authz"
	"github.com/siderolabs/talos/pkg/logging"
	"github.com/siderolabs/talos/pkg/machinery/api/machine"
	"github.com/siderolabs/talos/pkg/machinery/client"
	"github.com/siderolabs/talos/pkg/machinery/constants"
	"github.com/siderolabs/talos/pkg/machinery/role"
	"github.com/siderolabs/talos/pkg/startup"
)

// Main is the entrypoint of the metricsd process, which machined starts as /usr/bin/metricsd.
//
// It runs outside machined, because it faces the network: it has a user, an SELinux domain and a
// memory limit of its own, and machined restarts it when it exits.
func Main() {
	logger := logging.ZapLogger(
		logging.NewLogDestination(os.Stderr, zapcore.InfoLevel, logging.WithColoredLevels()),
	).With(logging.Component(constants.MetricsdServiceID))

	if err := run(os.Args[1:], logger); err != nil {
		logger.Fatal("metricsd failed", zap.Error(err))
	}
}

type arguments struct {
	listen   []netip.AddrPort
	allowed  []netip.Prefix
	tls      bool
	clientCA bool
}

func parseArguments(args []string) (arguments, error) {
	var result arguments

	flags := flag.NewFlagSet(constants.MetricsdServiceID, flag.ContinueOnError)

	flags.Func("listen", "address and port to serve on, can be repeated", func(s string) error {
		address, err := netip.ParseAddrPort(s)
		result.listen = append(result.listen, address)

		return err //nolint:wrapcheck // the flag package adds the flag and the value
	})
	flags.Func("allow", "subnet that may connect, can be repeated", func(s string) error {
		subnet, err := netip.ParsePrefix(s)
		result.allowed = append(result.allowed, subnet)

		return err //nolint:wrapcheck // as above
	})

	flags.BoolVar(&result.tls, "tls", false, "serve HTTPS with the certificate from machined")
	flags.BoolVar(&result.clientCA, "client-ca", false, "ask clients for a certificate from the CA that machined provides")

	if err := flags.Parse(args); err != nil {
		return arguments{}, fmt.Errorf("reading the arguments: %w", err)
	}

	if len(result.listen) == 0 || len(result.allowed) == 0 {
		return arguments{}, errors.New("metricsd needs at least one --listen and one --allow")
	}

	if result.clientCA && !result.tls {
		return arguments{}, errors.New("--client-ca needs --tls")
	}

	return result, nil
}

// tlsConfig returns nil if the arguments do not ask for TLS.
func (a arguments) tlsConfig() (*tls.Config, error) {
	if !a.tls {
		return nil, nil
	}

	file := func(name string) string { return filepath.Join(constants.MetricsdRuntimePath, name) }

	clientCA := ""
	if a.clientCA {
		clientCA = file(constants.MetricsdClientCAFilename)
	}

	return NewTLSConfig(file(constants.MetricsdCertFilename), file(constants.MetricsdKeyFilename), clientCA)
}

func run(commandLine []string, logger *zap.Logger) error {
	args, err := parseArguments(commandLine)
	if err != nil {
		return err
	}

	startup.LimitMaxProcs(constants.MetricsdMaxProcs)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	c, err := client.New(
		ctx,
		client.WithUnixSocket(constants.MachineSocketPath),
		client.WithGRPCDialOptions(grpc.WithTransportCredentials(insecure.NewCredentials())),
	)
	if err != nil {
		return fmt.Errorf("connecting to machined at %s: %w", constants.MachineSocketPath, err)
	}

	defer c.Close() //nolint:errcheck

	metrics, err := collector.New(collector.Options{
		ProcPath: "/proc",
		SysPath:  "/sys",
		Services: machinedServices(c.MachineService()),
	}, logger)
	if err != nil {
		return err
	}

	registry := prometheus.NewRegistry()

	if err := registry.Register(metrics); err != nil {
		return fmt.Errorf("registering the metrics: %w", err)
	}

	tlsConfig, err := args.tlsConfig()
	if err != nil {
		return err
	}

	listeners := make([]net.Listener, 0, len(args.listen))

	for _, address := range args.listen {
		listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", address.String())
		if err != nil {
			return fmt.Errorf("listening on %s: %w", address, err) // the process ends, which closes the others
		}

		listeners = append(listeners, listener)
	}

	return NewServer(registry, args.allowed, tlsConfig, logger).Run(ctx, listeners...)
}

// machinedServices lists the services with the reader role, the only one machined lets metricsd use.
func machinedServices(c machine.MachineServiceClient) collector.ServiceLister {
	md := metadata.Pairs()
	authz.SetMetadata(md, role.MakeSet(role.Reader))

	return func(ctx context.Context) ([]collector.Service, error) {
		resp, err := c.ServiceList(metadata.NewOutgoingContext(ctx, md), nil)
		if err != nil {
			return nil, fmt.Errorf("listing services: %w", err)
		}

		var services []collector.Service

		for _, msg := range resp.GetMessages() {
			for _, info := range msg.GetServices() {
				service := collector.Service{ID: info.GetId(), State: info.GetState()}

				if health := info.GetHealth(); health != nil && !health.GetUnknown() {
					service.Healthy = new(health.GetHealthy())
				}

				services = append(services, service)
			}
		}

		return services, nil
	}
}
