// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package kubernetes

import (
	"context"
	"errors"
	"fmt"

	"github.com/cosi-project/runtime/pkg/safe"
	"github.com/cosi-project/runtime/pkg/state"

	"github.com/siderolabs/talos/pkg/machinery/resources/k8s"
)

// checkManifestsDownloaded returns an error if the node lacks a manifest that its configuration lists.
//
// The sync deletes the objects that are in the inventory, but not in a manifest of the node. A node keeps
// the manifests in memory. If a URL does not answer after a reboot, the objects of a running component
// look as if the user had removed them, and with a CRD all its custom resources would go too.
func checkManifestsDownloaded(ctx context.Context, st state.State) error {
	config, err := safe.StateGetByID[*k8s.ExtraManifestsConfig](ctx, st, k8s.ExtraManifestsConfigID)
	if err != nil {
		return fmt.Errorf("reading which manifests the node needs: %w", err)
	}

	manifests, err := safe.StateListAll[*k8s.Manifest](ctx, st)
	if err != nil {
		return fmt.Errorf("listing the manifests of the node: %w", err)
	}

	var missing error

	for _, manifest := range config.TypedSpec().ExtraManifests {
		if manifest.URL == "" && manifest.InlineManifest == "" {
			continue // an inline manifest without contents has no objects
		}

		if _, found := manifests.Find(func(m *k8s.Manifest) bool { return m.Metadata().ID() == manifest.ManifestID() }); found {
			continue
		}

		// the name comes from the URL, but without its credentials
		missing = errors.Join(missing, fmt.Errorf("the node does not have the manifest %q", manifest.Name))
	}

	if missing == nil {
		return nil
	}

	return fmt.Errorf("the objects of these manifests would be deleted from the cluster:\n%w\n"+
		"see \"talosctl logs controller-runtime\" for the reason, make the URL work or remove it from the machine configuration, "+
		"or keep all objects with --manifests-no-prune", missing)
}
