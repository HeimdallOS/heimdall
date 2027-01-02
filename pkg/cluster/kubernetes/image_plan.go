// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package kubernetes

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/cosi-project/runtime/pkg/safe"

	"github.com/siderolabs/talos/pkg/kubernetes"
	"github.com/siderolabs/talos/pkg/machinery/client"
	"github.com/siderolabs/talos/pkg/machinery/config"
	configres "github.com/siderolabs/talos/pkg/machinery/resources/config"
)

const (
	kubeProxy          = "kube-proxy"
	imageConfigTimeout = 30 * time.Second
)

type nodeImages map[string]string

type imageConfig interface {
	Image() string
}

type componentImage struct {
	component string
	flag      string
	override  string
	config    imageConfig
}

// Resolve the whole plan before pulling or applying anything. Workers and
// control plane nodes may use different mirrors and kubelet variants.
func (options *UpgradeOptions) planImages(ctx context.Context, c *client.Client) error {
	options.images = make(map[string]nodeImages)

	for i, node := range slices.Concat(options.controlPlaneNodes, options.workerNodes) {
		nodeCtx, cancel := context.WithTimeout(client.WithNode(ctx, node), imageConfigTimeout)
		mc, err := safe.StateGetByID[*configres.MachineConfig](nodeCtx, c.State(), configres.ActiveID)
		cancel()

		if err != nil {
			return fmt.Errorf("reading machine configuration on %q: %w", node, err)
		}

		images, err := options.nodeImages(node, mc.Provider(), i < len(options.controlPlaneNodes))
		if err != nil {
			return fmt.Errorf("planning images on %q: %w", node, err)
		}

		options.images[node] = images
	}

	return nil
}

func (options *UpgradeOptions) nodeImages(node string, cfg config.Config, controlPlane bool) (nodeImages, error) {
	var components []componentImage

	if controlPlane {
		components = append(components,
			componentImage{kubeAPIServer, "apiserver-image", options.APIServerImage, cfg.K8sAPIServerConfig()},
			componentImage{kubeControllerManager, "controller-manager-image", options.ControllerManagerImage, cfg.K8sControllerManagerConfig()},
			componentImage{kubeScheduler, "scheduler-image", options.SchedulerImage, cfg.K8sSchedulerConfig()},
		)

		if proxy := cfg.K8sProxyConfig(); proxy != nil && proxy.Enabled() {
			components = append(components, componentImage{kubeProxy, "proxy-image", options.ProxyImage, proxy})
		}
	}

	if options.UpgradeKubelet {
		components = append(components, componentImage{kubelet, "kubelet-image", options.KubeletImage, cfg.K8sKubeletConfig()})
	}

	images := make(nodeImages, len(components))

	for _, component := range components {
		image, source, err := component.target(options.Path.ToVersion())
		if err != nil {
			return nil, fmt.Errorf("resolving %s from %s: %w", component.component, source, err)
		}

		images[component.component] = image
		options.Log(" > %q: %s image %s (from %s)", node, component.component, image, source)
	}

	return images, nil
}

func (component componentImage) target(version string) (string, string, error) {
	var current string
	if component.config != nil {
		current = component.config.Image()
	}

	image, source := current, "machine configuration"
	if component.override != "" {
		image, source = component.override, "--"+component.flag
	}

	if image == "" {
		return "", source, fmt.Errorf("no image configured, specify --%s", component.flag)
	}

	if component.component == kubelet {
		if tag, ok := kubernetes.VersionFromImageRef(current); ok {
			version += extractKubeletVersionSuffix(tag)
		}
	}

	target, err := retagImage(image, version)

	return target, source, err
}
