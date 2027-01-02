// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package container

import (
	"errors"
	"fmt"
)

// validateManifestOrder checks that every name in KubeManifestOrderConfig belongs to exactly one manifest.
//
// A name that belongs to no manifest would hold back nothing, and the user would not learn that the order
// does not apply. A name that belongs to two manifests does not say which of them comes first.
func (container *Container) validateManifestOrder() error {
	order := container.K8sManifestOrderConfig()
	if order == nil {
		return nil
	}

	defined := map[string]int{}

	for _, manifest := range container.K8sInlineManifestConfigs() {
		defined[manifest.Name()]++
	}

	for _, manifest := range container.K8sExternalManifestConfigs() {
		// the URLs in .cluster.extraManifests are named after themselves and cannot be listed
		if manifest.Name() != manifest.URL() {
			defined[manifest.Name()]++
		}
	}

	var errs error

	for _, name := range order.Manifests() {
		switch defined[name] {
		case 0:
			errs = errors.Join(errs, fmt.Errorf("KubeManifestOrderConfig: manifest %q is not defined: "+
				"add a KubeInlineManifestConfig or KubeExternalManifestConfig document with this name, or remove it from .manifests", name))
		case 1:
		default:
			errs = errors.Join(errs, fmt.Errorf("KubeManifestOrderConfig: %d manifests have the name %q: rename all but one of them", defined[name], name))
		}
	}

	return errs
}
