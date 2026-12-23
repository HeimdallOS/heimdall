// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package services

import (
	"context"
	"fmt"

	containerd "github.com/containerd/containerd/v2/client"
	"github.com/containerd/containerd/v2/pkg/namespaces"

	"github.com/siderolabs/talos/internal/pkg/containers/image"
	machineapi "github.com/siderolabs/talos/pkg/machinery/api/machine"
	"github.com/siderolabs/talos/pkg/machinery/constants"
	crires "github.com/siderolabs/talos/pkg/machinery/resources/cri"
)

// Upgrade pulls the installer image, then invokes the same handler as a gRPC upgrade and
// returns its actor ID.
func (m *nodeAPIMachine) Upgrade(ctx context.Context, req *machineapi.UpgradeRequest) (string, error) {
	if err := m.pullInstaller(ctx, req.GetImage()); err != nil {
		return "", err
	}

	resp, err := m.server.Upgrade(ctx, req)
	if err != nil {
		return "", fmt.Errorf("requesting an OS upgrade: %w", err)
	}

	return firstActorID(resp.GetMessages()), nil
}

// pullInstaller pulls the installer image into the system containerd before the upgrade
// handler does. The handler retries a pull that the registry answers with "not found" for
// minutes, longer than a request through kube-apiserver may take; this pull gives up at the
// first such answer, so a misspelled image is reported to kubectl. The handler then finds the
// image already pulled.
func (m *nodeAPIMachine) pullInstaller(ctx context.Context, ref string) error {
	client, err := containerd.New(constants.SystemContainerdAddress)
	if err != nil {
		return fmt.Errorf("connecting to the system containerd: %w", err)
	}

	defer client.Close() //nolint:errcheck

	resources := m.Resources()

	if _, err = image.PullWithRetriesAndTimeout(
		namespaces.WithNamespace(ctx, constants.SystemContainerdNamespace),
		crires.RegistryBuilder(resources), resources, client, ref,
		image.WithSkipIfAlreadyPulled(),
		image.WithMaxNotFoundRetries(0),
	); err != nil {
		return fmt.Errorf("pulling the installer image %q: %w", ref, err)
	}

	return nil
}
