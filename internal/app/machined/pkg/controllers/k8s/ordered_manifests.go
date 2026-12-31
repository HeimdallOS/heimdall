// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package k8s

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/cosi-project/runtime/pkg/resource"
	"github.com/siderolabs/go-kubernetes/kubernetes/ssa/object"
	"github.com/siderolabs/go-pointer"
	"go.uber.org/zap"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/restmapper"

	k8sadapter "github.com/siderolabs/talos/internal/app/machined/pkg/adapters/k8s"
	"github.com/siderolabs/talos/pkg/machinery/config/config"
	"github.com/siderolabs/talos/pkg/machinery/config/types/v1alpha1"
	"github.com/siderolabs/talos/pkg/machinery/resources/k8s"
)

const (
	// Manifest IDs sort lexically. The dot keeps ordered IDs distinct from legacy "99-<name>" IDs.
	orderedPriority = "99."
	crdTimeout      = time.Minute
	crdPollInterval = 500 * time.Millisecond
)

func orderedManifests(docs []config.Document, names manifestNamer) ([]k8s.ExtraManifest, bool) {
	// The container places the v1alpha1 configuration before the named documents.
	if len(docs) == 0 {
		return nil, false
	}

	cfg, ok := docs[0].(*v1alpha1.Config)
	if !ok || cfg.ClusterConfig == nil || !pointer.SafeDeref(cfg.ClusterConfig.OrderedManifests) {
		return nil, false
	}

	var manifests []k8s.ExtraManifest

	for _, external := range cfg.K8sExternalManifestConfigs() {
		manifests = append(manifests, externalManifest(external, names))
	}

	for _, inline := range cfg.K8sInlineManifestConfigs() {
		manifests = append(manifests, k8s.ExtraManifest{Name: inline.Name(), InlineManifest: inline.Contents()})
	}

	for _, doc := range docs[1:] {
		switch m := doc.(type) {
		case config.K8sExternalManifestConfig:
			manifests = append(manifests, externalManifest(m, names))
		case config.K8sInlineManifestConfig:
			manifests = append(manifests, k8s.ExtraManifest{Name: m.Name(), InlineManifest: m.Contents()})
		}
	}

	for i := range manifests {
		manifests[i].Priority = fmt.Sprintf("%s%08d", orderedPriority, i)
	}

	return manifests, true
}

func (ctrl *ManifestApplyController) apply(
	ctx context.Context,
	logger *zap.Logger,
	mapper *restmapper.DeferredDiscoveryRESTMapper,
	dyn dynamic.Interface,
	manifests resource.List,
	inv object.ObjMetadataSet,
) (object.ObjMetadataSet, error) {
	// Built-in manifests still use the standard namespace and CRD sort.
	first := slices.IndexFunc(manifests.Items, func(m resource.Resource) bool {
		return strings.HasPrefix(m.Metadata().ID(), orderedPriority)
	})
	if first < 0 {
		first = len(manifests.Items)
	}

	defaults := defaultObjects(resource.List{Items: manifests.Items[:first]})

	inv, err := ctrl.applyObjects(ctx, logger, mapper, dyn, defaults, inv)
	if err != nil {
		return inv, err
	}

	for _, manifest := range manifests.Items[first:] {
		for _, obj := range k8sadapter.Manifest(manifest.(*k8s.Manifest)).Objects() {
			inv, err = ctrl.applyInOrder(ctx, logger, mapper, dyn, obj, inv)
			if err != nil {
				return inv, fmt.Errorf("applying manifest %q: %w", manifest.Metadata().ID(), err)
			}
		}
	}

	return inv, nil
}

// applyInOrder applies one object and returns the inventory with it.
//
// A new CRD enters the inventory only after it is established. If the wait fails, the next attempt
// finds the CRD outside the inventory and waits again. A CRD that is in the inventory already needs
// no request, and one that the user deleted does not hold back the objects after it.
func (ctrl *ManifestApplyController) applyInOrder(
	ctx context.Context,
	logger *zap.Logger,
	mapper *restmapper.DeferredDiscoveryRESTMapper,
	dyn dynamic.Interface,
	obj *unstructured.Unstructured,
	inv object.ObjMetadataSet,
) (object.ObjMetadataSet, error) {
	next, err := ctrl.applyObjects(ctx, logger, mapper, dyn, []*unstructured.Unstructured{obj}, inv)
	if err != nil {
		return inv, err
	}

	if !isCRD(obj.GroupVersionKind()) || len(next) <= len(inv) {
		return next, nil
	}

	if err := waitForCRD(ctx, dyn, obj); err != nil {
		return inv, err
	}

	// Discovery cached the available types before this CRD existed.
	mapper.Reset()

	return next, nil
}

// readyManifests returns the manifests that can be applied now, and the ID of the ordered manifest
// that holds back the ones after it, if there is one.
//
// A failed download leaves a gap in the ordered manifests. The later ones are on the node all the
// same: talosctl upgrade-k8s deletes the objects of manifests that the node does not have.
func readyManifests(manifests []resource.Resource, cfg *k8s.ExtraManifestsConfig) (ready []resource.Resource, missing resource.ID) {
	ordered := map[resource.ID]resource.Resource{}

	for _, manifest := range manifests {
		if id := manifest.Metadata().ID(); strings.HasPrefix(id, orderedPriority) {
			ordered[id] = manifest
		} else {
			ready = append(ready, manifest)
		}
	}

	if cfg == nil {
		return ready, ""
	}

	for _, extra := range cfg.TypedSpec().ExtraManifests {
		if !strings.HasPrefix(extra.Priority, orderedPriority) {
			continue
		}

		id := extraManifestID(extra)

		manifest, ok := ordered[id]
		if !ok {
			return ready, id
		}

		ready = append(ready, manifest)
	}

	return ready, ""
}

func waitForCRD(ctx context.Context, dyn dynamic.Interface, obj *unstructured.Unstructured) error {
	crds := dyn.Resource(schema.GroupVersionResource{
		Group: obj.GroupVersionKind().Group, Version: obj.GroupVersionKind().Version, Resource: "customresourcedefinitions",
	})

	err := wait.PollUntilContextTimeout(ctx, crdPollInterval, crdTimeout, true, func(ctx context.Context) (bool, error) {
		crd, err := crds.Get(ctx, obj.GetName(), metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			return false, nil
		}

		if err != nil {
			return false, fmt.Errorf("reading CRD: %w", err)
		}

		return isEstablished(crd), nil
	})
	if err != nil {
		return fmt.Errorf("waiting up to %s for CRD %q to become established: %w", crdTimeout, obj.GetName(), err)
	}

	return nil
}

func isEstablished(crd *unstructured.Unstructured) bool {
	// The API server returns "conditions: null" until its controller has looked at a new CRD.
	conditions, found, err := unstructured.NestedFieldNoCopy(crd.Object, "status", "conditions")
	if err != nil || !found {
		return false
	}

	list, ok := conditions.([]any)
	if !ok {
		return false
	}

	return slices.ContainsFunc(list, func(condition any) bool {
		fields, ok := condition.(map[string]any)

		return ok && fields["type"] == "Established" && fields["status"] == "True"
	})
}
