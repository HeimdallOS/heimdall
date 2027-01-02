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
	"github.com/cosi-project/runtime/pkg/controller/generic/transform"
	"github.com/cosi-project/runtime/pkg/resource"
	"github.com/cosi-project/runtime/pkg/safe"
	"github.com/cosi-project/runtime/pkg/state"
	"github.com/hashicorp/go-multierror"
	"github.com/siderolabs/go-kubernetes/kubernetes/ssa/object"
	"go.uber.org/zap"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/restmapper"

	k8sadapter "github.com/siderolabs/talos/internal/app/machined/pkg/adapters/k8s"
	talosconfig "github.com/siderolabs/talos/pkg/machinery/config/config"
	"github.com/siderolabs/talos/pkg/machinery/resources/config"
	"github.com/siderolabs/talos/pkg/machinery/resources/k8s"
)

const (
	crdTimeout      = time.Minute
	crdPollInterval = 500 * time.Millisecond
)

// ManifestOrderController turns KubeManifestOrderConfig into the IDs of the Manifest resources to apply in order.
type ManifestOrderController = transform.Controller[*config.MachineConfig, *k8s.ManifestOrder]

// NewManifestOrderController instantiates the controller.
//
// It writes the resource on every control plane node, also without the document, so that ManifestApplyController
// can tell an empty order from one that is not there yet.
func NewManifestOrderController() *ManifestOrderController {
	return transform.NewController(
		transform.Settings[*config.MachineConfig, *k8s.ManifestOrder]{
			Name:                    "k8s.ManifestOrderController",
			MapMetadataOptionalFunc: controlplaneMapFunc(k8s.NewManifestOrder()),
			TransformFunc: func(_ context.Context, _ controller.Reader, _ *zap.Logger, machineConfig *config.MachineConfig, res *k8s.ManifestOrder) error {
				res.TypedSpec().Manifests = listedManifestIDs(machineConfig.Config())

				return nil
			},
		},
	)
}

// listedManifestIDs returns the IDs of the Manifest resources which KubeManifestOrderConfig lists, in its order.
//
// The validation of the machine configuration makes sure that every name belongs to exactly one manifest.
func listedManifestIDs(cfg talosconfig.Config) []resource.ID {
	order := cfg.K8sManifestOrderConfig()
	if order == nil {
		return nil
	}

	byName := map[string]resource.ID{}

	for _, manifest := range configuredManifests(cfg) {
		if manifest.listedAs != "" {
			byName[manifest.listedAs] = manifest.ManifestID()
		}
	}

	ids := make([]resource.ID, 0, len(order.Manifests()))

	for _, name := range order.Manifests() {
		if id, ok := byName[name]; ok {
			ids = append(ids, id)
		}
	}

	return ids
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

// readManifests returns the manifests to apply, and false while ManifestOrderController has not written the order yet.
func readManifests(ctx context.Context, r controller.Reader) (bootstrapManifests, bool, error) {
	order, err := safe.ReaderGetByID[*k8s.ManifestOrder](ctx, r, k8s.ManifestOrderID)
	if err != nil {
		if state.IsNotFoundError(err) {
			return bootstrapManifests{}, false, nil
		}

		return bootstrapManifests{}, false, fmt.Errorf("error reading the order of the manifests: %w", err)
	}

	manifests, err := r.List(ctx, resource.NewMetadata(k8s.ControlPlaneNamespaceName, k8s.ManifestType, "", resource.VersionUndefined))
	if err != nil {
		return bootstrapManifests{}, false, fmt.Errorf("error listing manifests: %w", err)
	}

	slices.SortFunc(manifests.Items, func(a, b resource.Resource) int {
		return cmp.Compare(a.Metadata().ID(), b.Metadata().ID())
	})

	return orderManifests(manifests.Items, order.TypedSpec().Manifests), true, nil
}

// orderManifests puts the listed manifests in the order of the list, after all others.
//
// A failed download leaves a gap. The manifests after the gap are on the node all the same, because
// talosctl upgrade-k8s deletes the objects of manifests that the node does not have, but they wait.
func orderManifests(manifests []resource.Resource, order []resource.ID) bootstrapManifests {
	var result bootstrapManifests

	listed := map[resource.ID]resource.Resource{}

	for _, id := range order {
		listed[id] = nil
	}

	for _, manifest := range manifests {
		if _, ok := listed[manifest.Metadata().ID()]; ok {
			listed[manifest.Metadata().ID()] = manifest
		} else {
			result.sorted = append(result.sorted, manifest)
		}
	}

	for _, id := range order {
		manifest := listed[id]
		if manifest == nil {
			result.missing = id

			break
		}

		result.ordered = append(result.ordered, manifest)
	}

	return result
}

// apply returns the new contents of the inventory, also with an error: the caller stores them in any case.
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
		return withoutNewCRDs(sorted, inv, next), sortedErr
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

// withoutNewCRDs returns the inventory with the objects that were applied, except for the CRDs that are
// new in it. The wait for them did not happen, and the next attempt waits only for CRDs it finds outside
// the inventory.
func withoutNewCRDs(objects []*unstructured.Unstructured, before, now object.ObjMetadataSet) object.ObjMetadataSet {
	for _, obj := range objects {
		if !isCRD(obj.GroupVersionKind()) {
			continue
		}

		if id, err := object.RuntimeToObjMeta(obj); err == nil && !before.Contains(id) {
			now = now.Remove(id)
		}
	}

	return now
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

	var conditions []crdCondition

	err := wait.PollUntilContextTimeout(ctx, crdPollInterval, crdTimeout, true, func(ctx context.Context) (bool, error) {
		crd, err := crds.Get(ctx, obj.GetName(), metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			return false, nil
		}

		if err != nil {
			return false, err //nolint:wrapcheck // wrapped below
		}

		conditions = crdConditions(crd)

		return isEstablished(conditions), nil
	})

	rejected := rejection(conditions)

	switch {
	case err == nil:
		return nil
	case rejected != "":
		return fmt.Errorf("the API server refuses CRD %q, correct or remove it: %s: %w", obj.GetName(), rejected, err)
	case ctx.Err() == nil && wait.Interrupted(err):
		return fmt.Errorf("CRD %q was not established within %s, the next attempt waits for it again: %s: %w",
			obj.GetName(), crdTimeout, describeConditions(conditions), err)
	default:
		return fmt.Errorf("waiting for CRD %q: %w", obj.GetName(), err)
	}
}

type crdCondition struct {
	kind, status, reason, message string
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
		reason, _ := fields["reason"].(string)
		message, _ := fields["message"].(string)

		conditions = append(conditions, crdCondition{kind: kind, status: status, reason: reason, message: message})
	}

	return conditions
}

func isEstablished(conditions []crdCondition) bool {
	return slices.ContainsFunc(conditions, func(c crdCondition) bool { return c.kind == "Established" && c.status == "True" })
}

// rejection says why the API server will never serve a CRD, for example because another CRD has one of its names.
//
// It is empty while the API server is still installing the CRD: then Established is False as well, but
// the names are accepted.
func rejection(conditions []crdCondition) string {
	for _, c := range conditions {
		if c.kind == "NamesAccepted" && c.status == "False" {
			return "NamesAccepted is False: " + c.message
		}
	}

	return ""
}

// describeConditions says what the API server last reported about a CRD that did not become established.
func describeConditions(conditions []crdCondition) string {
	if len(conditions) == 0 {
		return "the API server has reported no conditions yet"
	}

	states := make([]string, 0, len(conditions))

	for _, c := range conditions {
		state := c.kind + " is " + c.status
		if c.reason != "" {
			state += " (" + c.reason + ")"
		}

		states = append(states, state)
	}

	return "the API server reports " + strings.Join(states, ", ")
}
