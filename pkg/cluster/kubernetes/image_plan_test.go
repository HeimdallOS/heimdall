// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package kubernetes

import (
	"bytes"
	"testing"

	"github.com/siderolabs/go-kubernetes/kubernetes/upgrade"
	"github.com/stretchr/testify/require"

	"github.com/siderolabs/talos/pkg/machinery/config"
	"github.com/siderolabs/talos/pkg/machinery/config/configloader"
	"github.com/siderolabs/talos/pkg/machinery/config/configpatcher"
	"github.com/siderolabs/talos/pkg/machinery/resources/k8s"
)

func TestUpgradeImagesKeepConfiguredRepositories(t *testing.T) {
	cfg, err := configloader.NewFromBytes([]byte(`version: v1alpha1
machine:
  type: controlplane
  kubelet:
    image: registry.example:5000/os/kubelet:v1.34.0-slim@sha256:e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855
cluster:
  apiServer:
    image: registry.example:5000/k8s/api:v1.34.0
  controllerManager:
    image: registry.example:5000/k8s/controller:v1.34.0
  scheduler:
    image: registry.example:5000/k8s/scheduler:v1.34.0
  proxy:
    image: registry.example:5000/k8s/proxy:v1.34.0
`))
	require.NoError(t, err)

	path, err := upgrade.NewPath("1.34.0", "1.35.0")
	require.NoError(t, err)

	var log bytes.Buffer

	options := UpgradeOptions{Path: path, UpgradeKubelet: true, LogOutput: &log}
	require.NoError(t, options.Validate())

	images, err := options.nodeImages("cp1", cfg, true)
	require.NoError(t, err)
	require.Equal(t, nodeImages{
		kubeAPIServer:         "registry.example:5000/k8s/api:v1.35.0",
		kubeControllerManager: "registry.example:5000/k8s/controller:v1.35.0",
		kubeScheduler:         "registry.example:5000/k8s/scheduler:v1.35.0",
		kubeProxy:             "registry.example:5000/k8s/proxy:v1.35.0",
		kubelet:               "registry.example:5000/os/kubelet:v1.35.0-slim",
	}, images)

	for _, image := range images {
		require.Contains(t, log.String(), image+" (from machine configuration)")
	}

	assertPlannedPatches(t, cfg, options, images)

	log.Reset()
	options.APIServerImage = "other.example/api"
	options.UpgradeKubelet = false
	overridden, err := options.nodeImages("cp1", cfg, true)
	require.NoError(t, err)
	delete(images, kubelet)
	images[kubeAPIServer] = "other.example/api:v1.35.0"
	require.Equal(t, images, overridden)
	require.Contains(t, log.String(), "other.example/api:v1.35.0 (from --apiserver-image)")
}

func TestWorkerImagesUseOnlyTheLocalKubelet(t *testing.T) {
	cfg, err := configloader.NewFromBytes([]byte(`apiVersion: v1alpha1
kind: KubeletConfig
image: worker.example/os/kubelet:v1.34.0-fat
`))
	require.NoError(t, err)

	path, err := upgrade.NewPath("1.34.0", "1.35.0")
	require.NoError(t, err)

	options := UpgradeOptions{Path: path, UpgradeKubelet: true}
	images, err := options.nodeImages("worker1", cfg, false)
	require.NoError(t, err)
	require.Equal(t, nodeImages{kubelet: "worker.example/os/kubelet:v1.35.0-fat"}, images)
}

func TestUpgradeImagesSkipDisabledProxy(t *testing.T) {
	cfg, err := configloader.NewFromBytes([]byte(`apiVersion: v1alpha1
kind: KubeAPIServerConfig
image: mirror.example/api:v1.34.0
---
apiVersion: v1alpha1
kind: KubeControllerManagerConfig
image: mirror.example/controller:v1.34.0
---
apiVersion: v1alpha1
kind: KubeSchedulerConfig
image: mirror.example/scheduler:v1.34.0
---
apiVersion: v1alpha1
kind: KubeProxyConfig
enabled: false
`))
	require.NoError(t, err)

	path, err := upgrade.NewPath("1.34.0", "1.35.0")
	require.NoError(t, err)

	options := UpgradeOptions{Path: path}
	images, err := options.nodeImages("cp1", cfg, true)
	require.NoError(t, err)
	require.Equal(t, nodeImages{
		kubeAPIServer:         "mirror.example/api:v1.35.0",
		kubeControllerManager: "mirror.example/controller:v1.35.0",
		kubeScheduler:         "mirror.example/scheduler:v1.35.0",
	}, images)
}

func TestUpgradeImageOverridesTakePrecedence(t *testing.T) {
	cfg, err := configloader.NewFromBytes([]byte(`version: v1alpha1
machine:
  type: controlplane
  kubelet:
    image: mirror.example/os/kubelet:v1.34.0-fat
cluster: {}
`))
	require.NoError(t, err)

	path, err := upgrade.NewPath("1.34.0", "1.35.0")
	require.NoError(t, err)

	var log bytes.Buffer

	options := UpgradeOptions{
		Path: path, LogOutput: &log, UpgradeKubelet: true,
		KubeletImage:           "new.example/os/kubelet",
		ControllerManagerImage: "new.example/k8s/controller",
		APIServerImage:         "new.example/k8s/api",
		SchedulerImage:         "new.example/k8s/scheduler",
		ProxyImage:             "new.example/k8s/proxy",
	}
	require.NoError(t, options.Validate())

	images, err := options.nodeImages("cp1", cfg, true)
	require.NoError(t, err)
	require.Equal(t, nodeImages{
		kubelet:               "new.example/os/kubelet:v1.35.0-fat",
		kubeControllerManager: "new.example/k8s/controller:v1.35.0",
		kubeAPIServer:         "new.example/k8s/api:v1.35.0",
		kubeScheduler:         "new.example/k8s/scheduler:v1.35.0",
		kubeProxy:             "new.example/k8s/proxy:v1.35.0",
	}, images)
	for component, flag := range map[string]string{
		kubelet:               "kubelet-image",
		kubeControllerManager: "controller-manager-image",
		kubeAPIServer:         "apiserver-image",
		kubeScheduler:         "scheduler-image",
		kubeProxy:             "proxy-image",
	} {
		require.Contains(t, log.String(), images[component]+" (from --"+flag+")")
	}
}

func TestUpgradeRejectsMissingKubeletImage(t *testing.T) {
	cfg, err := configloader.NewFromBytes([]byte(`apiVersion: v1alpha1
kind: KubeletConfig
`))
	require.NoError(t, err)

	path, err := upgrade.NewPath("1.34.0", "1.35.0")
	require.NoError(t, err)

	options := UpgradeOptions{Path: path, UpgradeKubelet: true}
	_, err = options.nodeImages("worker1", cfg, false)
	require.ErrorContains(t, err, "specify --kubelet-image")
}

func assertPlannedPatches(t *testing.T, cfg config.Provider, options UpgradeOptions, images nodeImages) {
	t.Helper()

	for _, patcher := range []func(config.Container) (configpatcher.Patch, error){
		upgradeStaticPodPatcher(options, kubeAPIServer, images[kubeAPIServer], k8s.NewAPIServerConfig(kubeAPIServer)),
		upgradeStaticPodPatcher(options, kubeControllerManager, images[kubeControllerManager], k8s.NewControllerManagerConfig(kubeControllerManager)),
		upgradeStaticPodPatcher(options, kubeScheduler, images[kubeScheduler], k8s.NewSchedulerConfig(kubeScheduler)),
		patchKubeProxy(images[kubeProxy]),
		upgradeKubeletPatcher(options, images[kubelet], k8s.NewKubeletSpec(k8s.NamespaceName, kubelet)),
	} {
		patch, err := patcher(cfg)
		require.NoError(t, err)
		patched, err := configpatcher.Apply(configpatcher.WithConfig(cfg), []configpatcher.Patch{patch})
		require.NoError(t, err)
		cfg, err = patched.Config()
		require.NoError(t, err)
	}

	require.Equal(t, images[kubeAPIServer], cfg.K8sAPIServerConfig().Image())
	require.Equal(t, images[kubeControllerManager], cfg.K8sControllerManagerConfig().Image())
	require.Equal(t, images[kubeScheduler], cfg.K8sSchedulerConfig().Image())
	require.Equal(t, images[kubeProxy], cfg.K8sProxyConfig().Image())
	require.Equal(t, images[kubelet], cfg.K8sKubeletConfig().Image())
}
