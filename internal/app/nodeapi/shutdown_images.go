// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.
package nodeapi

import (
	"context"
	"fmt"

	apierrors "k8s.io/apimachinery/pkg/api/errors"

	commonapi "github.com/siderolabs/talos/pkg/machinery/api/common"
	machineapi "github.com/siderolabs/talos/pkg/machinery/api/machine"
)

// createShutdown powers off the named node.
func (l *local) createShutdown(ctx context.Context, k *kind, body []byte, dryRun bool) (object, error) {
	var s Shutdown
	if err := decodeAction(k, body, &s); err != nil {
		return nil, err
	}

	errs := checkActionMeta(k, s.TypeMeta, &s.ObjectMeta, s.Spec.NodeName)
	if len(errs) > 0 {
		return nil, errInvalid(k, s.Name, errs)
	}

	if err := l.checkTarget(ctx, k, s.Name, s.Spec.NodeName); err != nil {
		return nil, err
	}
	s.Labels = map[string]string{NodeLabel: s.Spec.NodeName}

	if dryRun {
		s.Status.Phase = PhaseDryRun
		s.Status.Message = fmt.Sprintf("node %s would be shut down", s.Spec.NodeName)
		return toObject(s)
	}

	actorID, err := l.machine.Shutdown(ctx, &machineapi.ShutdownRequest{
		Force: s.Spec.Force,
	})
	if err != nil {
		return nil, apierrors.NewBadRequest(fmt.Sprintf("node %s refused the shutdown: %s", s.Spec.NodeName, err))
	}

	s.Status.Phase = PhaseAccepted
	s.Status.ActorID = actorID
	s.Status.Message = fmt.Sprintf("node %s is shutting down", s.Spec.NodeName)
	return toObject(s)
}

// listImages returns the images in the containerd cache of this node.
func (l *local) listImages(ctx context.Context, node string) ([]object, error) {
	var result []object
	for _, ns := range []struct {
		id   commonapi.ContainerdNamespace
		name string
	}{
		{commonapi.ContainerdNamespace_NS_CRI, "cri"},
		{commonapi.ContainerdNamespace_NS_SYSTEM, "system"},
	} {
		imgs, err := l.machine.ImageList(ctx, ns.id)
		if err != nil {
			return nil, fmt.Errorf("listing images in namespace %s: %w", ns.name, err)
		}
		for _, img := range imgs {
			obj, err := toObject(Image{
				ObjectMeta: objectMeta(node, objectName(node, ns.name+"/"+img.GetName())),
				Status: ImageStatus{
					Name:      img.GetName(),
					Digest:    img.GetDigest(),
					Size:      img.Size,
					Namespace: ns.name,
				},
			})
			if err != nil {
				return nil, err
			}
			result = append(result, obj)
		}
	}
	return result, nil
}
