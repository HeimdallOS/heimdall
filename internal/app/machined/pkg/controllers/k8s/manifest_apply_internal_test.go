// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package k8s

import (
	"context"
	"errors"
	"testing"

	"github.com/cosi-project/runtime/pkg/resource"
	"github.com/siderolabs/go-kubernetes/kubernetes/ssa/inventory"
	"github.com/siderolabs/go-kubernetes/kubernetes/ssa/object"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/discovery/cached/memory"
	fakediscovery "k8s.io/client-go/discovery/fake"
	"k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/restmapper"
	clienttesting "k8s.io/client-go/testing"

	k8sadapter "github.com/siderolabs/talos/internal/app/machined/pkg/adapters/k8s"
	"github.com/siderolabs/talos/pkg/machinery/resources/k8s"
)

// memoryInventory remembers what was written to the cluster.
type memoryInventory struct {
	inventory.Inventory

	contents, written object.ObjMetadataSet
}

func (inv *memoryInventory) Get() object.ObjMetadataSet { return inv.contents }

func (inv *memoryInventory) Update(contents object.ObjMetadataSet) { inv.contents = contents }

func (inv *memoryInventory) Write(context.Context) error {
	inv.written = inv.contents

	return nil
}

// The controller creates every object that the inventory lacks. If a failed apply emptied it, objects
// that the user has deleted would come back.
func TestFailedApplyKeepsInventory(t *testing.T) {
	configMaps := schema.GroupResource{Resource: "configmaps"}

	configMap := func(name string) object.ObjMetadata {
		return object.ObjMetadata{GroupKind: schema.GroupKind{Kind: "ConfigMap"}, Namespace: "default", Name: name}
	}

	before := object.ObjMetadataSet{configMap("deleted-by-the-user")}
	withFirst := object.ObjMetadataSet{configMap("deleted-by-the-user"), configMap("first")}

	for _, tc := range []struct {
		name string
		// verb is the request for the second object which fails, or empty if the API server does not answer at all.
		verb     string
		err      error
		expected object.ObjMetadataSet
	}{
		{"an admission webhook that does not answer", "patch", apierrors.NewInternalError(context.DeadlineExceeded), withFirst},
		{"a namespace that is being deleted", "patch", apierrors.NewForbidden(configMaps, "second", errors.New("the namespace is being terminated")), withFirst},
		{"an overloaded API server", "get", apierrors.NewTooManyRequests("try again later", 1), withFirst},
		{"an API server that does not list its resources", "", errors.New("connection refused"), before},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dyn := fake.NewSimpleDynamicClient(runtime.NewScheme())
			discovery := &fakediscovery.FakeDiscovery{Fake: &clienttesting.Fake{Resources: []*metav1.APIResourceList{{
				GroupVersion: "v1",
				APIResources: []metav1.APIResource{{Name: "configmaps", Kind: "ConfigMap", Namespaced: true}},
			}}}}

			if tc.verb == "" {
				discovery.PrependReactor("*", "*", func(clienttesting.Action) (bool, runtime.Object, error) { return true, nil, tc.err })
			}

			dyn.PrependReactor("*", "configmaps", func(action clienttesting.Action) (bool, runtime.Object, error) {
				// a get and a patch both have the name of the object
				name := action.(interface{ GetName() string }).GetName() //nolint:forcetypeassert,errcheck

				switch {
				case name == "second" && action.GetVerb() == tc.verb:
					return true, nil, tc.err
				case action.GetVerb() == "patch":
					return true, &unstructured.Unstructured{}, nil
				default:
					return true, nil, apierrors.NewNotFound(configMaps, name)
				}
			})

			manifest := k8s.NewManifest(k8s.ControlPlaneNamespaceName, "99-test")
			require.NoError(t, k8sadapter.Manifest(manifest).SetYAML([]byte(
				"apiVersion: v1\nkind: ConfigMap\nmetadata: {name: first}\n---\napiVersion: v1\nkind: ConfigMap\nmetadata: {name: second}\n",
			)))

			inv := &memoryInventory{contents: before}

			err := (&ManifestApplyController{}).applyAndStore(
				t.Context(), zap.NewNop(), restmapper.NewDeferredDiscoveryRESTMapper(memory.NewMemCacheClient(discovery)), dyn,
				bootstrapManifests{sorted: []resource.Resource{manifest}}, inv,
			)

			require.ErrorIs(t, err, tc.err)
			require.ElementsMatch(t, tc.expected, inv.written)
		})
	}
}
