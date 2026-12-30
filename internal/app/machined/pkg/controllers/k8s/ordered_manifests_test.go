// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package k8s

import (
	"context"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cosi-project/runtime/pkg/resource"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/discovery/cached/memory"
	fakediscovery "k8s.io/client-go/discovery/fake"
	"k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/restmapper"
	clienttesting "k8s.io/client-go/testing"

	k8sadapter "github.com/siderolabs/talos/internal/app/machined/pkg/adapters/k8s"
	"github.com/siderolabs/talos/pkg/machinery/config/configloader"
	"github.com/siderolabs/talos/pkg/machinery/config/configpatcher"
	"github.com/siderolabs/talos/pkg/machinery/resources/k8s"
)

func TestManifestsKeepConfigurationOrderOnlyWhenEnabled(t *testing.T) {
	const source = `version: v1alpha1
cluster:
  orderedManifests: true
  extraManifests:
    - https://example.org/z
    - https://example.org/a
  inlineManifests:
    - name: z
      contents: first
    - name: a
      contents: second
---
apiVersion: v1alpha1
kind: KubeInlineManifestConfig
name: last-inline
manifest: third
---
apiVersion: v1alpha1
kind: KubeExternalManifestConfig
name: last-external
url: https://example.org/external
`

	legacy, err := configloader.NewFromBytes([]byte(strings.Replace(source, "  orderedManifests: true\n", "", 1)))
	require.NoError(t, err)

	_, enabled := orderedManifests(legacy.Documents(), manifestNamer{})
	require.False(t, enabled)

	cfg, err := configloader.NewFromBytes([]byte(source))
	require.NoError(t, err)

	manifests, enabled := orderedManifests(cfg.Documents(), manifestNamer{})
	require.True(t, enabled)

	var names []string

	for i, m := range manifests {
		names = append(names, m.Name)

		if i > 0 {
			require.Less(t, manifests[i-1].Priority, m.Priority)
		}
	}

	require.Equal(t, []string{"https://example.org/z", "https://example.org/a", "z", "a", "last-inline", "last-external"}, names)
}

func TestPatchCanTurnOffOrderedManifests(t *testing.T) {
	patches, err := configpatcher.LoadPatches([]string{"cluster:\n  orderedManifests: false\n"})
	require.NoError(t, err)

	base := configpatcher.WithBytes([]byte("version: v1alpha1\ncluster:\n  orderedManifests: true\n"))
	result, err := configpatcher.Apply(base, patches)
	require.NoError(t, err)

	cfg, err := result.Config()
	require.NoError(t, err)

	_, enabled := orderedManifests(cfg.Documents(), manifestNamer{})
	require.False(t, enabled)
}

func testManifest(t *testing.T, id, contents string) *k8s.Manifest {
	t.Helper()

	m := k8s.NewManifest(k8s.ControlPlaneNamespaceName, id)
	require.NoError(t, k8sadapter.Manifest(m).SetYAML([]byte(contents)))

	return m
}

const crdYAML = `apiVersion: apiextensions.k8s.io/v1
kind: CustomResourceDefinition
metadata:
  name: widgets.example.org
`

func TestOrderedManifestsRefreshDiscoveryBeforeDependentObject(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		crd := testManifest(t, "99.00000000-z-definition", crdYAML)
		widget := testManifest(t, "99.00000001-a-widget", `apiVersion: example.org/v1
kind: Widget
metadata:
  name: sample
`)
		dyn := fake.NewSimpleDynamicClient(runtime.NewScheme())
		discovery := &fakediscovery.FakeDiscovery{Fake: &clienttesting.Fake{}}
		discovery.Resources = []*metav1.APIResourceList{{
			GroupVersion: "apiextensions.k8s.io/v1",
			APIResources: []metav1.APIResource{{Name: "customresourcedefinitions", Kind: "CustomResourceDefinition"}},
		}}

		mapper := restmapper.NewDeferredDiscoveryRESTMapper(memory.NewMemCacheClient(discovery))
		var events []string

		dyn.PrependReactor("patch", "*", func(action clienttesting.Action) (bool, runtime.Object, error) {
			events = append(events, action.GetResource().Resource)

			return true, &unstructured.Unstructured{}, nil
		})
		dyn.PrependReactor("get", "customresourcedefinitions", func(clienttesting.Action) (bool, runtime.Object, error) {
			if len(events) == 0 {
				return false, nil, nil
			}

			if len(events) == 1 {
				events = append(events, "pending")

				return true, &unstructured.Unstructured{Object: map[string]any{
					"status": map[string]any{"conditions": []any{map[string]any{"type": "Established", "status": "False"}}},
				}}, nil
			}

			events = append(events, "established")
			discovery.Resources = append(discovery.Resources, &metav1.APIResourceList{
				GroupVersion: "example.org/v1",
				APIResources: []metav1.APIResource{{Name: "widgets", Kind: "Widget"}},
			})

			return true, &unstructured.Unstructured{Object: map[string]any{
				"status": map[string]any{"conditions": []any{map[string]any{"type": "Established", "status": "True"}}},
			}}, nil
		})

		ctrl := &ManifestApplyController{}
		manifests := resource.List{Items: []resource.Resource{crd, widget}}
		inv, err := ctrl.apply(t.Context(), zap.NewNop(), mapper, dyn, manifests, nil)
		require.NoError(t, err)
		require.Len(t, inv, 2)
		require.Equal(t, []string{"customresourcedefinitions", "pending", "established", "widgets"}, events)
	})
}

func TestDefaultOrderStillMovesNamespacesAndCRDsFirst(t *testing.T) {
	m := testManifest(t, "99-default", `apiVersion: v1
kind: ConfigMap
metadata:
  name: config
---
apiVersion: v1
kind: Namespace
metadata:
  name: example
---`+"\n"+crdYAML)

	objects := defaultObjects(resource.List{Items: []resource.Resource{m}})
	require.Len(t, objects, 3)
	require.Equal(t, "Namespace", objects[0].GetKind())
	require.Equal(t, "CustomResourceDefinition", objects[1].GetKind())
	require.Equal(t, "ConfigMap", objects[2].GetKind())
}

func TestOrderedManifestsWaitAgainAfterInterruptedApply(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := testManifest(t, "99.00000000-definitions", crdYAML)
		obj := k8sadapter.Manifest(m).Objects()[0]
		dyn := fake.NewSimpleDynamicClient(runtime.NewScheme(), obj)
		discovery := &fakediscovery.FakeDiscovery{Fake: &clienttesting.Fake{}}
		discovery.Resources = []*metav1.APIResourceList{{
			GroupVersion: "apiextensions.k8s.io/v1",
			APIResources: []metav1.APIResource{{Name: "customresourcedefinitions", Kind: "CustomResourceDefinition"}},
		}}

		mapper := restmapper.NewDeferredDiscoveryRESTMapper(memory.NewMemCacheClient(discovery))
		ctrl := &ManifestApplyController{}
		manifests := resource.List{Items: []resource.Resource{m, testManifest(t, "99.00000001-dependent", `apiVersion: example.org/v1
kind: Widget
metadata:
  name: sample
`)}}

		start := time.Now()
		inv, err := ctrl.apply(t.Context(), zap.NewNop(), mapper, dyn, manifests, nil)
		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.ErrorContains(t, err, "definitions")
		require.ErrorContains(t, err, "widgets.example.org")
		require.Equal(t, time.Minute, time.Since(start))
		require.Len(t, inv, 1)
		for _, action := range dyn.Actions() {
			require.Equal(t, "customresourcedefinitions", action.GetResource().Resource)
		}

		dyn.ClearActions()
		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		defer cancel()

		_, err = ctrl.apply(ctx, zap.NewNop(), mapper, dyn, manifests, inv)
		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.Len(t, dyn.Actions(), 1)
		require.Equal(t, "customresourcedefinitions", dyn.Actions()[0].GetResource().Resource)
	})
}
