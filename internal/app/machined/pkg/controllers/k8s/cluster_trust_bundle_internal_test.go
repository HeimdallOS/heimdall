// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package k8s

import (
	"testing"

	"github.com/stretchr/testify/assert"

	configk8s "github.com/siderolabs/talos/pkg/machinery/config/types/k8s"
	"github.com/siderolabs/talos/pkg/machinery/resources/k8s"
)

func TestSwitchOnClusterTrustBundle(t *testing.T) {
	t.Parallel()

	enabled := configk8s.NewKubeMachineCAConfigV1Alpha1()
	enabled.MachineCAClusterTrustBundle = new(true)

	for image, expected := range map[string]bool{
		"registry.k8s.io/kube-apiserver:v1.32.9":                false,
		"registry.k8s.io/kube-apiserver:v1.33.0":                true,
		"registry.k8s.io/kube-apiserver:v1.36.4":                true,
		"registry.k8s.io/kube-apiserver:v1.36.4@sha256:" + hash: true,
		"registry.k8s.io/kube-apiserver:v1.37.0-rc.0":           false,
		"registry.k8s.io/kube-apiserver:v1.37.0":                false,
		"registry.k8s.io/kube-apiserver:v1.38.0":                false,
		"registry.k8s.io/kube-apiserver:custom":                 false,
	} {
		assert.Equal(t, expected, switchOnClusterTrustBundle(enabled, image), image)
		assert.False(t, switchOnClusterTrustBundle(nil, image), image)
		assert.False(t, switchOnClusterTrustBundle(configk8s.NewKubeMachineCAConfigV1Alpha1(), image), image)
	}
}

const hash = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"

func TestAddClusterTrustBundleArgs(t *testing.T) {
	t.Parallel()

	args := map[string]k8s.ArgValues{
		"feature-gates": {Values: []string{"ClusterTrustBundleProjection=false,Other=true"}},
		"v":             {Values: []string{"4"}},
	}

	addClusterTrustBundleArgs(args)

	assert.Equal(t, map[string]k8s.ArgValues{
		"feature-gates":  {Values: []string{"ClusterTrustBundle=true", "ClusterTrustBundleProjection=true", "ClusterTrustBundleProjection=false,Other=true"}},
		"runtime-config": {Values: []string{"certificates.k8s.io/v1beta1/clustertrustbundles=true"}},
		"v":              {Values: []string{"4"}},
	}, args)
}

func TestWithClusterTrustBundleGates(t *testing.T) {
	t.Parallel()

	extraConfig := map[string]any{
		"maxPods":      200,
		"featureGates": map[string]any{"ClusterTrustBundleProjection": false, "Other": true},
	}

	assert.Equal(t, map[string]any{
		"maxPods":      200,
		"featureGates": map[string]any{"ClusterTrustBundle": true, "ClusterTrustBundleProjection": false, "Other": true},
	}, withClusterTrustBundleGates(extraConfig))

	assert.Equal(t, map[string]any{"ClusterTrustBundleProjection": false, "Other": true}, extraConfig["featureGates"], "the machine configuration must not change")

	assert.Equal(t, map[string]any{
		"featureGates": map[string]any{"ClusterTrustBundle": true, "ClusterTrustBundleProjection": true},
	}, withClusterTrustBundleGates(nil))
}
