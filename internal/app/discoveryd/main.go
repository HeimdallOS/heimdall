// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

// Package discoveryd runs the in-cluster discovery service on control plane nodes.
//
// machined starts it as the discoveryd system service. The server is the
// HeimdallOS/discovery-service module, restricted to the ID of the cluster the
// node belongs to and protected by a certificate that machined issues from the
// machine CA.
package discoveryd

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"

	"github.com/HeimdallOS/discovery-service/pkg/service"

	"github.com/siderolabs/talos/pkg/machinery/constants"
	"github.com/siderolabs/talos/pkg/startup"
)

// Main is the entrypoint of discoveryd.
func Main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer cancel()

	clusterID := flag.String("cluster-id", "", "the ID of the cluster to serve; requests for other clusters are refused")

	flag.Parse()

	if *clusterID == "" {
		return errors.New("discoveryd needs --cluster-id: it serves only the cluster the node belongs to")
	}

	startup.LimitMaxProcs(constants.DiscoverydMaxProcs)

	cfg := service.DefaultConfig()
	cfg.ListenAddr = net.JoinHostPort("", strconv.Itoa(constants.DiscoveryServicePort))
	// The metrics endpoint is left off: the node exposes no other unauthenticated HTTP port.
	cfg.HTTPAddr = ""
	cfg.ClusterID = *clusterID
	cfg.TLSCertFile = filepath.Join(constants.DiscoverydRuntimePath, constants.DiscoverydCertFilename)
	cfg.TLSKeyFile = filepath.Join(constants.DiscoverydRuntimePath, constants.DiscoverydKeyFilename)
	cfg.SnapshotPath = filepath.Join(constants.DiscoverydDataPath, constants.DiscoverydSnapshotFilename)

	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))

	if err := service.Run(ctx, cfg, logger, nil); err != nil {
		return fmt.Errorf("discovery service failed: %w", err)
	}

	return nil
}
