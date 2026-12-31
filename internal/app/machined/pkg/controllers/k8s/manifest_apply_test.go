// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package k8s

import (
	"context"
	"errors"
	"testing"

	"github.com/cosi-project/runtime/pkg/resource"
	"github.com/siderolabs/go-kubernetes/kubernetes/ssa/object"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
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

// The controller creates every object that the inventory lacks. If a failed apply emptied it, objects
// that the user has deleted would come back.
func TestFailedApplyKeepsInventory(t *testing.T) {
	configMaps := schema.GroupResource{Resource: "configmaps"}

	for _, tc := range []struct {
		name string
		verb string
		err  error
	}{
		{"an admission webhook that does not answer", "patch", apierrors.NewInternalError(context.DeadlineExceeded)},
		{"a namespace that is being deleted", "patch", apierrors.NewForbidden(configMaps, "new", errors.New("the namespace is being terminated"))},
		{"an overloaded API server", "get", apierrors.NewTooManyRequests("try again later", 1)},
		{"an API server that does not list its resources", "", errors.New("connection refused")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dyn := fake.NewSimpleDynamicClient(runtime.NewScheme())
			discovery := &fakediscovery.FakeDiscovery{Fake: &clienttesting.Fake{Resources: []*metav1.APIResourceList{{
				GroupVersion: "v1",
				APIResources: []metav1.APIResource{{Name: "configmaps", Kind: "ConfigMap", Namespaced: true}},
			}}}}

			fail := func(clienttesting.Action) (bool, runtime.Object, error) { return true, nil, tc.err }

			if tc.verb == "" {
				discovery.PrependReactor("*", "*", fail)
			} else {
				dyn.PrependReactor(tc.verb, "configmaps", fail)
			}

			manifest := k8s.NewManifest(k8s.ControlPlaneNamespaceName, "99-test")
			require.NoError(t, k8sadapter.Manifest(manifest).SetYAML([]byte("apiVersion: v1\nkind: ConfigMap\nmetadata: {name: new}\n")))

			before := object.ObjMetadataSet{{GroupKind: schema.GroupKind{Kind: "ConfigMap"}, Namespace: "default", Name: "deleted-by-the-user"}}

			after, err := (&ManifestApplyController{}).apply(
				t.Context(), zap.NewNop(), restmapper.NewDeferredDiscoveryRESTMapper(memory.NewMemCacheClient(discovery)), dyn,
				resource.List{Items: []resource.Resource{manifest}}, before,
			)

			require.ErrorIs(t, err, tc.err)
			require.Equal(t, before, after)
		})
	}
}
