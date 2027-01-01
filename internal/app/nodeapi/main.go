// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package nodeapi

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/siderolabs/talos/pkg/logging"
	"github.com/siderolabs/talos/pkg/machinery/client"
	"github.com/siderolabs/talos/pkg/machinery/constants"
	"github.com/siderolabs/talos/pkg/machinery/role"
	"github.com/siderolabs/talos/pkg/startup"
)

// ServiceID is the ID of the nodeapi service and the name of its process.
const ServiceID = "nodeapi"

// Main is the entrypoint of the nodeapi process, which machined starts as /usr/bin/nodeapi.
//
// nodeapi runs outside machined so that the server facing the network does not share PID 1 with
// the init system: it has its own cgroup and memory limit, and machined restarts it when it exits.
func Main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	startup.LimitMaxProcs(constants.NodeAPIMaxProcs)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	logger := logging.ZapLogger(
		logging.NewLogDestination(os.Stderr, zapcore.DebugLevel, logging.WithColoredLevels()),
	).With(logging.Component(ServiceID))

	// nodeapi authorizes every caller itself before it acts on the node, so towards machined
	// it acts as an administrator, which is what the handlers it called in-process could do.
	c, err := client.New(
		ctx,
		client.WithUnixSocket(constants.MachineSocketPath),
		client.WithGRPCDialOptions(
			append(
				[]grpc.DialOption{grpc.WithTransportCredentials(insecure.NewCredentials())},
				withRoles(role.MakeSet(role.Admin))...,
			)...,
		),
	)
	if err != nil {
		return fmt.Errorf("connecting to machined at %s: %w", constants.MachineSocketPath, err)
	}

	defer c.Close() //nolint:errcheck

	machine := &machinedSocket{
		machine: c.MachineClient,
		images:  c.ImageService(),
		state:   c.State(),
	}

	tel, telErr := initTelemetry(ctx, c.State())
	if telErr != nil {
		// Telemetry init failure is non-fatal: nodeapi continues without it.
		logger.Warn("telemetry init failed, continuing without OTLP", zap.Error(telErr))
	}

	if tel != nil {
		defer tel.shutdown()
	}

	return NewServer(machine, logger).WithTelemetry(tel).Run(ctx)
}
