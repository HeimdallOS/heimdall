// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package nodeapi

import (
	"context"
	"fmt"

	commonapi "github.com/siderolabs/talos/pkg/machinery/api/common"
)

// imageSources lists the containerd namespaces and drivers that nodeapi exposes.
// Names and pairs match containerdInstance() in cmd/talosctl/cmd/talos/image.go.
var imageSources = []struct {
	name string
	inst *commonapi.ContainerdInstance
}{
	{
		// "cri" — the k8s.io namespace inside the CRI containerd instance.
		name: "cri",
		inst: &commonapi.ContainerdInstance{
			Driver:    commonapi.ContainerDriver_CRI,
			Namespace: commonapi.ContainerdNamespace_NS_CRI,
		},
	},
	{
		// "system" — the system namespace inside the CRI containerd instance
		// (used by the kubelet itself and etcd).
		name: "system",
		inst: &commonapi.ContainerdInstance{
			Driver:    commonapi.ContainerDriver_CRI,
			Namespace: commonapi.ContainerdNamespace_NS_SYSTEM,
		},
	},
	{
		// "inmem" — Talos's own containerd instance (system services: apid, machined, …).
		name: "inmem",
		inst: &commonapi.ContainerdInstance{
			Driver:    commonapi.ContainerDriver_CONTAINERD,
			Namespace: commonapi.ContainerdNamespace_NS_SYSTEM,
		},
	},
}

// listImages returns the images in the containerd cache of this node across all three namespaces.
func (l *local) listImages(ctx context.Context, node string) ([]object, error) {
	var result []object

	for _, src := range imageSources {
		imgs, err := l.machine.ImageList(ctx, src.inst)
		if err != nil {
			return nil, fmt.Errorf("listing images in namespace %s: %w", src.name, err)
		}

		for _, img := range imgs {
			obj, err := toObject(Image{
				APIVersion: GroupVersion,
				Kind:       "Image",
				ObjectMeta: objectMeta(node, objectName(node, src.name+"/"+img.GetName())),
				Status: ImageStatus{
					Name:      img.GetName(),
					Digest:    img.GetDigest(),
					Size:      img.Size,
					Namespace: src.name,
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
