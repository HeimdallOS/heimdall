// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package container

import (
	"errors"
	"fmt"
)

// validateManifestOrder checks that every name in KubeManifestOrderConfig belongs to exactly one manifest.
func (container *Container) validateManifestOrder() error {
	order := container.K8sManifestOrderConfig()
	if order == nil {
		return nil
	}

	manifests := map[string]int{}

	for _, manifest := range container.K8sExternalManifestConfigs() {
		// An entry of extraManifests comes with its URL as the name.
		if manifest.Name() != manifest.URL() {
			manifests[manifest.Name()]++
		}
	}

	for _, manifest := range container.K8sInlineManifestConfigs() {
		manifests[manifest.Name()]++
	}

	var errs error

	for _, name := range order.ManifestOrder() {
		switch count := manifests[name]; count {
		case 0:
			errs = errors.Join(errs, fmt.Errorf("KubeManifestOrderConfig: there is no manifest named %q, "+
				"use the name of a KubeExternalManifestConfig, a KubeInlineManifestConfig or an entry of .cluster.inlineManifests", name))
		case 1:
		default:
			errs = errors.Join(errs, fmt.Errorf("KubeManifestOrderConfig: %d manifests are named %q, give each its own name", count, name))
		}
	}

	return errs
}
