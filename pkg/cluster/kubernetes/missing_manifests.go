// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package kubernetes

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/cosi-project/runtime/pkg/safe"
	"github.com/cosi-project/runtime/pkg/state"
	"google.golang.org/grpc/metadata"

	"github.com/siderolabs/talos/pkg/machinery/redactable"
	"github.com/siderolabs/talos/pkg/machinery/resources/k8s"
)

// checkPrune returns an error if the sync would delete objects only because the node lacks a manifest.
//
// The sync deletes the objects that are in the inventory, but not in a manifest of the node. A node keeps
// the manifests in memory. After a restart it has none until it has rendered the default ones and
// downloaded the others. Until then the objects of running components look as if the user had removed
// them, and with a CRD all its custom resources would go too.
//
// A dry run deletes nothing, so it only gets a warning.
func checkPrune(ctx context.Context, st state.State, useSSA bool, options UpgradeOptions) error {
	if !useSSA || options.NoPrune {
		return nil // the sync does not delete anything
	}

	md, _ := metadata.FromOutgoingContext(ctx)
	node := strings.Join(slices.Concat(md.Get("node"), md.Get("nodes")), ",")

	missing, err := missingManifests(ctx, st)
	if err != nil {
		return fmt.Errorf("node %q: %w", node, err)
	}

	if len(missing) == 0 {
		return nil
	}

	err = fmt.Errorf("node %q: the sync deletes the objects which are not in a manifest of this node, and it does not have all manifests:\n%w\n"+
		"see \"talosctl logs controller-runtime\" for the reason, then make the URL work or remove the manifest from the machine configuration, "+
		"or delete nothing with --manifests-no-prune", node, errors.Join(missing...))

	if options.DryRun {
		options.Log("WARNING: without --dry-run the sync stops here: %s", err)

		return nil
	}

	return err
}

func missingManifests(ctx context.Context, st state.State) ([]error, error) {
	config, err := safe.StateGetByID[*k8s.ExtraManifestsConfig](ctx, st, k8s.ExtraManifestsConfigID)
	if err != nil {
		return nil, fmt.Errorf("reading which manifests the node needs: %w", err)
	}

	present, err := safe.StateListAll[*k8s.Manifest](ctx, st)
	if err != nil {
		return nil, fmt.Errorf("listing the manifests of the node: %w", err)
	}

	var missing []error

	// the node renders all of them at once, and some of them do not depend on the configuration
	if _, found := present.Find(func(m *k8s.Manifest) bool { return m.Metadata().Owner() == k8s.DefaultManifestsOwner }); !found {
		missing = append(missing, errors.New("  the default manifests, such as CoreDNS, are not there: after a restart, wait a minute and try again"))
	}

	return append(missing, missingExtraManifests(config.TypedSpec().ExtraManifests, present)...), nil
}

func missingExtraManifests(listed []k8s.ExtraManifest, present safe.List[*k8s.Manifest]) []error {
	var missing []error

	seen := map[string]k8s.ExtraManifest{}

	for _, manifest := range listed {
		if manifest.URL == "" && manifest.InlineManifest == "" {
			continue // an inline manifest without contents has no objects
		}

		id := manifest.ManifestID()

		// nodes before v1.15.0-heimdall.4 use the URL as the name, together with its credentials
		name, _ := redactable.RedactURL(manifest.Name)

		if other, taken := seen[id]; taken {
			if other.URL != manifest.URL || other.InlineManifest != manifest.InlineManifest {
				missing = append(missing, fmt.Errorf("  two manifests have the name %q, and the node keeps only one of them: rename the other one", name))
			}

			continue
		}

		seen[id] = manifest

		if _, found := present.Find(func(m *k8s.Manifest) bool { return m.Metadata().ID() == id }); !found {
			missing = append(missing, fmt.Errorf("  %q is not there", name))
		}
	}

	return missing
}
