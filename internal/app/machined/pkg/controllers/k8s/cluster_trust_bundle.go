// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package k8s

import (
	"maps"
	"slices"

	"github.com/siderolabs/go-kubernetes/kubernetes/compatibility"

	"github.com/siderolabs/talos/pkg/machinery/config/config"
	"github.com/siderolabs/talos/pkg/machinery/resources/k8s"
)

// clusterTrustBundleRuntimeConfig makes kube-apiserver serve ClusterTrustBundle while it is a beta API.
const clusterTrustBundleRuntimeConfig = "certificates.k8s.io/v1beta1/clustertrustbundles=true"

// clusterTrustBundleGates are the feature gates of ClusterTrustBundle and of mounting it into a pod.
var clusterTrustBundleGates = []string{"ClusterTrustBundle", "ClusterTrustBundleProjection"}

// switchOnClusterTrustBundle returns true if the configuration needs ClusterTrustBundle, and the component of
// this version has it switched off by default.
//
// Kubernetes 1.33 is the first version with the beta API. It is stable and always on since 1.37, where the gates
// must not be set: a later version drops them, and a component does not start with a gate it does not know.
func switchOnClusterTrustBundle(cfg config.K8sMachineCAConfig, image string) bool {
	if cfg == nil || !cfg.ClusterTrustBundle() {
		return false
	}

	version := compatibility.VersionFromImageRef(image)

	return version.Major == 1 && version.Minor >= 33 && version.Minor <= 36
}

// addClusterTrustBundleArgs puts the values before the ones of the user, as the last value of a gate wins.
func addClusterTrustBundleArgs(extraArgs map[string]k8s.ArgValues) {
	gates := make([]string, 0, len(clusterTrustBundleGates))

	for _, gate := range clusterTrustBundleGates {
		gates = append(gates, gate+"=true")
	}

	extraArgs["feature-gates"] = k8s.ArgValues{Values: slices.Concat(gates, extraArgs["feature-gates"].Values)}
	extraArgs["runtime-config"] = k8s.ArgValues{Values: slices.Concat([]string{clusterTrustBundleRuntimeConfig}, extraArgs["runtime-config"].Values)}
}

// withClusterTrustBundleGates returns a copy of the extra kubelet configuration, the gates set by the user win.
func withClusterTrustBundleGates(extraConfig map[string]any) map[string]any {
	gates := map[string]any{}

	for _, gate := range clusterTrustBundleGates {
		gates[gate] = true
	}

	if userGates, ok := extraConfig["featureGates"].(map[string]any); ok {
		maps.Copy(gates, userGates)
	}

	result := map[string]any{}
	maps.Copy(result, extraConfig)
	result["featureGates"] = gates

	return result
}
