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
		id := manifest.Metadata().ID()

		for _, obj := range k8sadapter.Manifest(manifest.(*k8s.Manifest)).Objects() {
			next, applyErr := ctrl.applyObjects(ctx, logger, mapper, dyn, []*unstructured.Unstructured{obj}, inv)
			if applyErr != nil {
				return inv, fmt.Errorf("applying manifest %q: %w", id, applyErr)
			}

			inv = next

			if !isCRD(obj.GroupVersionKind()) {
				continue
			}

			// A previous attempt may have added the CRD to inventory before it was established.
			if err = waitForCRD(ctx, dyn, obj); err != nil {
				return inv, fmt.Errorf("applying manifest %q: %w", id, err)
			}

			// Discovery cached the available types before this CRD existed.
			mapper.Reset()
		}
	}

	return inv, nil
}

func waitForCRD(ctx context.Context, dyn dynamic.Interface, obj *unstructured.Unstructured) error {
	resource := schema.GroupVersionResource{
		Group: obj.GroupVersionKind().Group, Version: obj.GroupVersionKind().Version, Resource: "customresourcedefinitions",
	}

	err := wait.PollUntilContextTimeout(ctx, crdPollInterval, crdTimeout, true, func(ctx context.Context) (bool, error) {
		crd, err := dyn.Resource(resource).Get(ctx, obj.GetName(), metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			return false, nil
		}

		if err != nil {
			return false, fmt.Errorf("reading CRD: %w", err)
		}

		conditions, _, err := unstructured.NestedSlice(crd.Object, "status", "conditions")
		if err != nil {
			return false, fmt.Errorf("reading CRD conditions: %w", err)
		}

		for _, condition := range conditions {
			fields, ok := condition.(map[string]any)
			if ok && fields["type"] == "Established" && fields["status"] == "True" {
				return true, nil
			}
		}

		return false, nil
	})
	if err != nil {
		return fmt.Errorf("waiting up to %s for CRD %q to become established: %w", crdTimeout, obj.GetName(), err)
	}

	return nil
}
