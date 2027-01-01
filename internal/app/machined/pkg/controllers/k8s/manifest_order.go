// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package k8s

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/cosi-project/runtime/pkg/controller"
	"github.com/cosi-project/runtime/pkg/resource"
	"github.com/cosi-project/runtime/pkg/safe"
	"github.com/cosi-project/runtime/pkg/state"
	"github.com/hashicorp/go-multierror"
	"github.com/siderolabs/gen/xslices"
	"github.com/siderolabs/go-kubernetes/kubernetes/ssa/object"
	"go.uber.org/zap"
	apiextensionsv1 "k8s.io/apiextensions-api/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/restmapper"

	k8sadapter "github.com/siderolabs/talos/internal/app/machined/pkg/adapters/k8s"
	"github.com/siderolabs/talos/pkg/machinery/resources/config"
	"github.com/siderolabs/talos/pkg/machinery/resources/k8s"
)

const (
	crdTimeout      = time.Minute
	crdPollInterval = 500 * time.Millisecond
)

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

func (m bootstrapManifests) haveOrder() bool {
	return len(m.ordered) > 0 || m.missing != ""
}

func readManifests(ctx context.Context, r controller.Reader) (bootstrapManifests, error) {
	manifests, err := r.List(ctx, resource.NewMetadata(k8s.ControlPlaneNamespaceName, k8s.ManifestType, "", resource.VersionUndefined))
	if err != nil {
		return bootstrapManifests{}, fmt.Errorf("error listing manifests: %w", err)
	}

	slices.SortFunc(manifests.Items, func(a, b resource.Resource) int {
		return cmp.Compare(a.Metadata().ID(), b.Metadata().ID())
	})

	// The manifests are made from the configuration. Read after them, the order is never older than they are,
	// so a patch that adds manifests and their order at the same time is not applied without the order.
	order, err := manifestOrder(ctx, r)
	if err != nil {
		return bootstrapManifests{}, err
	}

	return orderManifests(manifests.Items, order), nil
}

// manifestOrder returns the IDs of the manifests that KubeManifestOrderConfig lists.
func manifestOrder(ctx context.Context, r controller.Reader) ([]resource.ID, error) {
	cfg, err := safe.ReaderGetByID[*config.MachineConfig](ctx, r, config.ActiveID)
	if err != nil {
		if state.IsNotFoundError(err) {
			return nil, nil
		}

		return nil, fmt.Errorf("reading the order of the manifests: %w", err)
	}

	order := cfg.Config().K8sManifestOrderConfig()
	if order == nil {
		return nil, nil
	}

	return xslices.Map(order.ManifestOrder(), func(name string) resource.ID {
		return k8s.ExtraManifest{Name: name, Priority: extraManifestPriority}.ManifestID()
	}), nil
}

// orderManifests takes the manifests of the order out of the sorted ones.
//
// A failed download leaves a gap. The manifests after the gap are on the node all the same, because
// talosctl upgrade-k8s deletes the objects of manifests that the node does not have.
func orderManifests(manifests []resource.Resource, order []resource.ID) bootstrapManifests {
	var result bootstrapManifests

	listed := map[resource.ID]resource.Resource{}

	for _, manifest := range manifests {
		if id := manifest.Metadata().ID(); slices.Contains(order, id) {
			listed[id] = manifest
		} else {
			result.sorted = append(result.sorted, manifest)
		}
	}

	for _, id := range order {
		manifest, ok := listed[id]
		if !ok {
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
	next, sortedErr := ctrl.applyObjects(ctx, logger, mapper, dyn, sortedObjects(manifests.sorted), inv)

	if !manifests.haveOrder() {
		return next, sortedErr
	}

	if sortedErr != nil && !canContinue(sortedErr) {
		return next.Diff(newCRDs(inv, next)), sortedErr
	}

	inv, waitErr := waitForNewCRDs(ctx, mapper, dyn, inv, next)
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
	next, err := ctrl.applyObjects(ctx, logger, mapper, dyn, []*unstructured.Unstructured{obj}, inv)
	if err != nil {
		return next, err
	}

	return waitForNewCRDs(ctx, mapper, dyn, inv, next)
}

// waitForNewCRDs returns the inventory without the CRDs that were not established in time.
//
// The next attempt then finds these CRDs outside the inventory and waits again. A CRD that was in the
// inventory before needs no request, and one that the user deleted does not hold back other objects.
func waitForNewCRDs(
	ctx context.Context,
	mapper *restmapper.DeferredDiscoveryRESTMapper,
	dyn dynamic.Interface,
	before, now object.ObjMetadataSet,
) (object.ObjMetadataSet, error) {
	added := newCRDs(before, now)
	if len(added) == 0 {
		return now, nil
	}

	ctx, cancel := context.WithTimeout(ctx, crdTimeout)
	defer cancel()

	var (
		pending object.ObjMetadataSet
		errs    error
	)

	for _, crd := range added {
		if err := waitForCRD(ctx, dyn, crd.Name); err != nil {
			pending = append(pending, crd)
			errs = errors.Join(errs, err)
		}
	}

	// Discovery cached the available types before these CRDs existed.
	mapper.Reset()

	return now.Diff(pending), errs
}

func newCRDs(before, now object.ObjMetadataSet) object.ObjMetadataSet {
	return xslices.Filter(now.Diff(before), func(id object.ObjMetadata) bool {
		return id.GroupKind == apiextensionsv1.Kind("CustomResourceDefinition")
	})
}

func waitForCRD(ctx context.Context, dyn dynamic.Interface, name string) error {
	crds := dyn.Resource(apiextensionsv1.SchemeGroupVersion.WithResource("customresourcedefinitions"))

	err := wait.PollUntilContextCancel(ctx, crdPollInterval, true, func(ctx context.Context) (bool, error) {
		crd, err := crds.Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return false, err //nolint:wrapcheck // wrapped below
		}

		return isEstablished(crd)
	})

	switch {
	case err == nil:
		return nil
	case errors.Is(err, context.DeadlineExceeded):
		return fmt.Errorf("the API server did not establish CRD %q within %s: %w", name, crdTimeout, err)
	default:
		return fmt.Errorf("waiting for CRD %q: %w", name, err)
	}
}

// isEstablished returns an error if the API server refuses to serve the CRD.
func isEstablished(obj *unstructured.Unstructured) (bool, error) {
	var crd apiextensionsv1.CustomResourceDefinition

	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(obj.Object, &crd); err != nil {
		return false, fmt.Errorf("reading its status: %w", err)
	}

	for _, condition := range crd.Status.Conditions {
		switch {
		case condition.Type == apiextensionsv1.Established && condition.Status == apiextensionsv1.ConditionTrue:
			return true, nil
		case condition.Type == apiextensionsv1.NamesAccepted && condition.Status == apiextensionsv1.ConditionFalse:
			return false, fmt.Errorf("the API server did not accept its names, correct or remove it: %s", condition.Message)
		}
	}

	return false, nil
}
