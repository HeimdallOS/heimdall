// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package k8s

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/cosi-project/runtime/pkg/controller"
	"github.com/cosi-project/runtime/pkg/resource"
	"github.com/cosi-project/runtime/pkg/safe"
	"github.com/cosi-project/runtime/pkg/state"
	"github.com/hashicorp/go-multierror"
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
	// extraManifestPrefix starts the ID of every manifest from the cluster configuration.
	extraManifestPrefix = "99-"
	crdTimeout          = time.Minute
	crdPollInterval     = 500 * time.Millisecond
)

// clusterManifests returns the manifests of the cluster configuration, and whether bootstrap has to apply
// them in this order.
func clusterManifests(cfg config.Config, docs []config.Document, names manifestNamer) ([]k8s.ExtraManifest, bool) {
	var manifests []k8s.ExtraManifest

	for _, manifest := range cfg.K8sExternalManifestConfigs() {
		manifests = append(manifests, externalManifest(manifest, names))
	}

	for _, manifest := range cfg.K8sInlineManifestConfigs() {
		manifests = append(manifests, inlineManifest(manifest, names))
	}

	order, enabled := manifestOrder(docs, names)
	if !enabled {
		return manifests, false
	}

	return reorder(manifests, order), true
}

// manifestOrder returns the IDs of the manifests of the cluster configuration in the order in which
// bootstrap applies them. It returns false if the configuration does not ask for an order.
func manifestOrder(docs []config.Document, names manifestNamer) ([]resource.ID, bool) {
	// The container places the v1alpha1 configuration before the named documents.
	if len(docs) == 0 {
		return nil, false
	}

	cfg, ok := docs[0].(*v1alpha1.Config)
	if !ok || cfg.ClusterConfig == nil || !pointer.SafeDeref(cfg.ClusterConfig.OrderedManifests) {
		return nil, false
	}

	var order []resource.ID

	// The list ends with the URLs of a custom CNI. Here they come first: one extraManifests URL that
	// cannot be downloaded must not leave the cluster without a network.
	external := cfg.K8sExternalManifestConfigs()
	cni := len(cfg.ClusterConfig.ExtraManifests)

	for _, manifest := range slices.Concat(external[cni:], external[:cni]) {
		order = append(order, externalManifest(manifest, names).ManifestID())
	}

	for _, inline := range cfg.K8sInlineManifestConfigs() {
		order = append(order, inlineManifest(inline, names).ManifestID())
	}

	for _, doc := range docs[1:] {
		switch m := doc.(type) {
		case config.K8sExternalManifestConfig:
			order = append(order, externalManifest(m, names).ManifestID())
		case config.K8sInlineManifestConfig:
			order = append(order, inlineManifest(m, names).ManifestID())
		}
	}

	return order, true
}

// reorder changes nothing but the order. An ID must have the same contents with and without the order,
// because talosctl upgrade-k8s deletes the objects that are no longer in any manifest.
func reorder(manifests []k8s.ExtraManifest, order []resource.ID) []k8s.ExtraManifest {
	byID := map[resource.ID]k8s.ExtraManifest{}

	for _, manifest := range manifests {
		byID[manifest.ManifestID()] = manifest // of several manifests with one ID, the last one is applied
	}

	ordered := make([]k8s.ExtraManifest, 0, len(order))

	for _, id := range order {
		if manifest, ok := byID[id]; ok {
			ordered = append(ordered, manifest)
			delete(byID, id)
		}
	}

	return ordered
}

func inlineManifest(manifest config.K8sInlineManifestConfig, names manifestNamer) k8s.ExtraManifest {
	return k8s.ExtraManifest{
		Name:           names.unique(manifest.Name(), manifest.Contents()),
		Priority:       "99", // make sure extra manifests come last
		InlineManifest: manifest.Contents(),
	}
}

// bootstrapManifests are the manifests that can be applied now.
type bootstrapManifests struct {
	// sorted manifests get the standard order: namespaces, CRDs, everything else.
	sorted []resource.Resource
	// ordered manifests are applied after the sorted ones, exactly in this order.
	ordered []resource.Resource
	// missing is the ID of the manifest that the rest of the ordered ones wait for.
	missing resource.ID
}

func (m bootstrapManifests) all() []resource.Resource {
	return slices.Concat(m.sorted, m.ordered)
}

func readManifests(ctx context.Context, r controller.Reader) (bootstrapManifests, error) {
	manifests, err := r.List(ctx, resource.NewMetadata(k8s.ControlPlaneNamespaceName, k8s.ManifestType, "", resource.VersionUndefined))
	if err != nil {
		return bootstrapManifests{}, fmt.Errorf("error listing manifests: %w", err)
	}

	slices.SortFunc(manifests.Items, func(a, b resource.Resource) int {
		return cmp.Compare(a.Metadata().ID(), b.Metadata().ID())
	})

	cfg, err := safe.ReaderGetByID[*k8s.ExtraManifestsConfig](ctx, r, k8s.ExtraManifestsConfigID)
	if err != nil && !state.IsNotFoundError(err) {
		return bootstrapManifests{}, fmt.Errorf("error reading the list of extra manifests: %w", err)
	}

	if cfg == nil || !cfg.TypedSpec().Ordered {
		return bootstrapManifests{sorted: manifests.Items}, nil
	}

	return orderManifests(manifests.Items, cfg.TypedSpec().ExtraManifests), nil
}

// orderManifests puts the manifests of the cluster configuration in the order of the list.
//
// A failed download leaves a gap. The manifests after the gap are on the node all the same, because
// talosctl upgrade-k8s deletes the objects of manifests that the node does not have. For the same
// reason a node can still have a manifest that is no longer in the list. It is not applied.
func orderManifests(manifests []resource.Resource, list []k8s.ExtraManifest) bootstrapManifests {
	var result bootstrapManifests

	extra := map[resource.ID]resource.Resource{}

	for _, manifest := range manifests {
		if id := manifest.Metadata().ID(); strings.HasPrefix(id, extraManifestPrefix) {
			extra[id] = manifest
		} else {
			result.sorted = append(result.sorted, manifest)
		}
	}

	for _, entry := range list {
		id := entry.ManifestID()
		if !strings.HasPrefix(id, extraManifestPrefix) {
			continue
		}

		manifest, ok := extra[id]
		if !ok {
			result.missing = id

			break
		}

		result.ordered = append(result.ordered, manifest)
	}

	return result
}

func (ctrl *ManifestApplyController) apply(
	ctx context.Context,
	logger *zap.Logger,
	mapper *restmapper.DeferredDiscoveryRESTMapper,
	dyn dynamic.Interface,
	manifests bootstrapManifests,
	inv object.ObjMetadataSet,
) (object.ObjMetadataSet, error) {
	sorted := defaultObjects(manifests.sorted)

	if len(manifests.ordered) == 0 && manifests.missing == "" {
		return ctrl.applyObjects(ctx, logger, mapper, dyn, sorted, inv)
	}

	next, sortedErr := ctrl.applyObjects(ctx, logger, mapper, dyn, sorted, inv)

	if sortedErr != nil && !canContinue(sortedErr) {
		return inv, sortedErr
	}

	inv, waitErr := waitForNewCRDs(ctx, mapper, dyn, sorted, inv, next)
	sortedErr = errors.Join(sortedErr, waitErr)

	for _, manifest := range manifests.ordered {
		for _, obj := range k8sadapter.Manifest(manifest.(*k8s.Manifest)).Objects() {
			var err error

			inv, err = ctrl.applyInOrder(ctx, logger, mapper, dyn, obj, inv)
			if err != nil {
				return inv, errors.Join(sortedErr, fmt.Errorf("applying manifest %q: %w", manifest.Metadata().ID(), err))
			}
		}
	}

	return inv, sortedErr
}

// canContinue reports whether the ordered manifests can be applied after this error of the sorted ones.
// An object of the cloud provider can need a CRD or a namespace from the ordered manifests.
func canContinue(err error) bool {
	var objectErrs *multierror.Error

	return errors.As(err, &objectErrs) || apierrors.IsNotFound(err)
}

// applyInOrder applies one object and returns the inventory with it.
func (ctrl *ManifestApplyController) applyInOrder(
	ctx context.Context,
	logger *zap.Logger,
	mapper *restmapper.DeferredDiscoveryRESTMapper,
	dyn dynamic.Interface,
	obj *unstructured.Unstructured,
	inv object.ObjMetadataSet,
) (object.ObjMetadataSet, error) {
	objects := []*unstructured.Unstructured{obj}

	next, err := ctrl.applyObjects(ctx, logger, mapper, dyn, objects, inv)
	if err != nil {
		return inv, err
	}

	return waitForNewCRDs(ctx, mapper, dyn, objects, inv, next)
}

// waitForNewCRDs waits for the CRDs that are in the inventory now but were not before, and returns the
// inventory without the CRDs that did not become established.
//
// The next attempt then finds these CRDs outside the inventory and waits again. A CRD that was in the
// inventory already needs no request, and one that the user deleted does not hold back other objects.
func waitForNewCRDs(
	ctx context.Context,
	mapper *restmapper.DeferredDiscoveryRESTMapper,
	dyn dynamic.Interface,
	objects []*unstructured.Unstructured,
	before, now object.ObjMetadataSet,
) (object.ObjMetadataSet, error) {
	var errs error

	for _, obj := range objects {
		if !isCRD(obj.GroupVersionKind()) {
			continue
		}

		id, err := object.RuntimeToObjMeta(obj)
		if err != nil {
			return now, fmt.Errorf("reading the metadata of CRD %q: %w", obj.GetName(), err)
		}

		if before.Contains(id) || !now.Contains(id) {
			continue
		}

		if err := waitForCRD(ctx, dyn, obj); err != nil {
			now = now.Remove(id)
			errs = errors.Join(errs, err)

			continue
		}

		// Discovery cached the available types before this CRD existed.
		mapper.Reset()
	}

	return now, errs
}

func waitForCRD(ctx context.Context, dyn dynamic.Interface, obj *unstructured.Unstructured) error {
	crds := dyn.Resource(schema.GroupVersionResource{
		Group: obj.GroupVersionKind().Group, Version: obj.GroupVersionKind().Version, Resource: "customresourcedefinitions",
	})
	rejected := ""

	err := wait.PollUntilContextTimeout(ctx, crdPollInterval, crdTimeout, true, func(ctx context.Context) (bool, error) {
		crd, err := crds.Get(ctx, obj.GetName(), metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			return false, nil
		}

		if err != nil {
			return false, err //nolint:wrapcheck // wrapped below
		}

		conditions := crdConditions(crd)
		rejected = rejectedConditions(conditions)

		return isEstablished(conditions), nil
	})
	switch {
	case err == nil:
		return nil
	case rejected != "":
		return fmt.Errorf("CRD %q was not established, correct or remove it: %s: %w", obj.GetName(), rejected, err)
	case ctx.Err() == nil && wait.Interrupted(err):
		return fmt.Errorf("CRD %q was not established within %s: %w", obj.GetName(), crdTimeout, err)
	default:
		return fmt.Errorf("waiting for CRD %q: %w", obj.GetName(), err)
	}
}

type crdCondition struct {
	kind, status, message string
}

func crdConditions(crd *unstructured.Unstructured) []crdCondition {
	// The API server returns "conditions: null" until its controller has looked at a new CRD.
	field, _, _ := unstructured.NestedFieldNoCopy(crd.Object, "status", "conditions") //nolint:errcheck // a CRD without conditions is not established
	list, _ := field.([]any)

	conditions := make([]crdCondition, 0, len(list))

	for _, item := range list {
		fields, _ := item.(map[string]any)
		kind, _ := fields["type"].(string)
		status, _ := fields["status"].(string)
		message, _ := fields["message"].(string)

		conditions = append(conditions, crdCondition{kind: kind, status: status, message: message})
	}

	return conditions
}

func isEstablished(conditions []crdCondition) bool {
	return slices.ContainsFunc(conditions, func(c crdCondition) bool { return c.kind == "Established" && c.status == "True" })
}

// rejectedConditions says why the API server does not serve a CRD, for example a name that another CRD has.
func rejectedConditions(conditions []crdCondition) string {
	var reasons []string

	for _, c := range conditions {
		if c.status == "False" {
			reasons = append(reasons, c.kind+" is False: "+c.message)
		}
	}

	return strings.Join(reasons, ", ")
}
