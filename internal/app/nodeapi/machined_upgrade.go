// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package nodeapi

import (
	"context"
	"errors"
	"fmt"
	"io"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/siderolabs/talos/pkg/machinery/api/common"
	machineapi "github.com/siderolabs/talos/pkg/machinery/api/machine"
)

// Upgrade has machined pull the installer image, then asks it for the upgrade over its local
// socket and returns the actor ID of the request.
//
// The upgrade handler pulls the image too, but it retries a pull that the registry answers with
// "not found" for minutes, longer than a request through kube-apiserver may take. A pull through
// the image API is a single attempt, so a misspelled image is reported to kubectl at once. Any
// other failure is left to the handler, which knows which of them are worth another attempt.
func (m *machinedSocket) Upgrade(ctx context.Context, req *machineapi.UpgradeRequest) (string, error) {
	if err := m.pullInstaller(ctx, req.GetImage()); status.Code(err) == codes.NotFound {
		return "", err
	}

	resp, err := m.machine.Upgrade(ctx, req)
	if err != nil {
		return "", fmt.Errorf("requesting an OS upgrade: %w", err)
	}

	return firstActorID(resp.GetMessages()), nil
}

// pullInstaller has machined pull the image into the system containerd, where the upgrade handler
// looks for it, and waits until the pull ends.
func (m *machinedSocket) pullInstaller(ctx context.Context, ref string) error {
	return m.PullImage(ctx, &common.ContainerdInstance{
		Driver:    common.ContainerDriver_CONTAINERD,
		Namespace: common.ContainerdNamespace_NS_SYSTEM,
	}, ref)
}

// PullImage has machined pull an image into the containerd instance and waits until the pull ends.
func (m *machinedSocket) PullImage(ctx context.Context, inst *common.ContainerdInstance, ref string) error {
	stream, err := m.images.Pull(ctx, &machineapi.ImageServicePullRequest{Containerd: inst, ImageRef: ref})
	if err != nil {
		return fmt.Errorf("pulling the image %q: %w", ref, err)
	}
	// the messages before the end of the stream report the progress of the layers
	for {
		_, err = stream.Recv()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("pulling the image %q: %w", ref, err)
		}
	}
}
