// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package nodeapi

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

// Upgrade pulls the installer image, then asks machined for the upgrade over its local
// socket and returns the actor ID of the request.
func (m *machinedSocket) Upgrade(ctx context.Context, req *machineapi.UpgradeRequest) (string, error) {
	pull := m.pull
	if pull == nil {
		pull = m.pullInstaller
	}

	if err := pull(ctx, req.GetImage()); err != nil {
		return "", err
	}

	resp, err := m.machine.Upgrade(ctx, req)
	if err != nil {
		return "", fmt.Errorf("requesting an OS upgrade: %w", err)
	}

	return firstActorID(resp.GetMessages()), nil
}

// pullInstaller pulls the installer image into the system containerd before the upgrade
// handler does. The handler retries a pull that the registry answers with "not found" for
// minutes, longer than a request through kube-apiserver may take; this pull gives up at the
// first such answer, so a misspelled image is reported to kubectl. The handler then finds the
// image already pulled. nodeapi runs as root without capabilities, which is enough to reach
// the socket of the system containerd, owned by root.
func (m *machinedSocket) pullInstaller(ctx context.Context, ref string) error {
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
