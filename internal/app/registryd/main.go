// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

// Package registryd serves the image cache of the node to containerd.
package registryd

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"slices"
	"syscall"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"

	"github.com/siderolabs/talos/internal/app/machined/pkg/system/services/registry"
	"github.com/siderolabs/talos/pkg/logging"
	"github.com/siderolabs/talos/pkg/machinery/constants"
	"github.com/siderolabs/talos/pkg/startup"
)

// Main is the entrypoint of the registryd process, which machined starts as /usr/bin/registryd.
//
// It runs outside machined, because every pod on the host network can send it requests: it has a
// user, an SELinux domain and a memory limit of its own, and machined restarts it when it exits.
func Main() {
	logger := logging.ZapLogger(
		logging.NewLogDestination(os.Stderr, zapcore.DebugLevel, logging.WithColoredLevels()),
	).With(logging.Component(constants.RegistrydServiceID))

	if err := run(os.Args[1:], logger); err != nil {
		logger.Fatal("registryd failed", zap.Error(err))
	}
}

func run(commandLine []string, logger *zap.Logger) error {
	roots, err := parseRoots(commandLine)
	if err != nil {
		return err
	}

	startup.LimitMaxProcs(constants.RegistrydMaxProcs)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// a volume can appear after the start, so a root which does not exist is skipped on each request
	files := registry.NewMultiPathFS(slices.Values(roots))

	if err := registry.NewService(files, logger).Run(ctx); err != nil {
		return fmt.Errorf("serving the image cache: %w", err)
	}

	return nil
}

func parseRoots(args []string) ([]string, error) {
	var roots []string

	flags := flag.NewFlagSet(constants.RegistrydServiceID, flag.ContinueOnError)

	flags.Func("root", "directory with an image cache, can be repeated, the first one with a file wins", func(root string) error {
		roots = append(roots, root)

		return nil
	})

	if err := flags.Parse(args); err != nil {
		return nil, fmt.Errorf("reading the arguments: %w", err)
	}

	if len(roots) == 0 {
		return nil, errors.New("registryd needs at least one --root")
	}

	return roots, nil
}
