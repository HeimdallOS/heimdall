// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package nodeapi

import (
	"context"
	"log"
	"os"
	"os/signal"
	"syscall"

	"go.uber.org/zap/zapcore"

	"github.com/siderolabs/talos/pkg/logging"
	"github.com/siderolabs/talos/pkg/machinery/constants"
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

	machine, connection, err := ConnectMachine(ctx, constants.MachineSocketPath)
	if err != nil {
		return err
	}

	defer connection.Close() //nolint:errcheck

	return NewServer(machine, logger).Run(ctx)
}
