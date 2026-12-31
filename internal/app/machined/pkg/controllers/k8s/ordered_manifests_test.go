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
	"github.com/siderolabs/go-kubernetes/kubernetes/ssa/object"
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

	names := make([]string, 0, len(manifests))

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
		widget := testManifest(t, "99.00000001-a-widget", widgetYAML)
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
					"status": map[string]any{"conditions": nil}, // what the API server returns first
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

const widgetYAML = `apiVersion: example.org/v1
kind: Widget
metadata:
  name: sample
`

func newMapper(resources ...*metav1.APIResourceList) *restmapper.DeferredDiscoveryRESTMapper {
	resources = append(resources, &metav1.APIResourceList{
		GroupVersion: "apiextensions.k8s.io/v1",
		APIResources: []metav1.APIResource{{Name: "customresourcedefinitions", Kind: "CustomResourceDefinition"}},
	})

	return restmapper.NewDeferredDiscoveryRESTMapper(memory.NewMemCacheClient(
		&fakediscovery.FakeDiscovery{Fake: &clienttesting.Fake{Resources: resources}},
	))
}

func TestOrderedManifestsWaitAgainAfterInterruptedApply(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := testManifest(t, "99.00000000-definitions", crdYAML)
		dyn := fake.NewSimpleDynamicClient(runtime.NewScheme(), k8sadapter.Manifest(m).Objects()[0])
		mapper := newMapper()
		ctrl := &ManifestApplyController{}
		manifests := resource.List{Items: []resource.Resource{m, testManifest(t, "99.00000001-dependent", widgetYAML)}}

		var inv object.ObjMetadataSet

		for range 2 {
			start := time.Now()

			var err error

			inv, err = ctrl.apply(t.Context(), zap.NewNop(), mapper, dyn, manifests, inv)
			require.ErrorIs(t, err, context.DeadlineExceeded)
			require.ErrorContains(t, err, "definitions")
			require.ErrorContains(t, err, "widgets.example.org")
			require.Equal(t, time.Minute, time.Since(start))
			require.Empty(t, inv, "a CRD that is not established yet must not count as applied")
		}

		for _, action := range dyn.Actions() {
			require.Equal(t, "customresourcedefinitions", action.GetResource().Resource)
		}
	})
}

func TestOrderedManifestsSkipAppliedCRDs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// The CRD was applied earlier, and the user has deleted it since.
		m := testManifest(t, "99.00000000-definitions", crdYAML)
		meta, err := object.RuntimeToObjMeta(k8sadapter.Manifest(m).Objects()[0])
		require.NoError(t, err)

		later := testManifest(t, "99.00000001-later", "apiVersion: v1\nkind: Namespace\nmetadata:\n  name: later\n")
		dyn := fake.NewSimpleDynamicClient(runtime.NewScheme())
		dyn.PrependReactor("patch", "*", func(clienttesting.Action) (bool, runtime.Object, error) {
			return true, &unstructured.Unstructured{}, nil
		})

		mapper := newMapper(&metav1.APIResourceList{GroupVersion: "v1", APIResources: []metav1.APIResource{{Name: "namespaces", Kind: "Namespace"}}})
		ctrl := &ManifestApplyController{}
		manifests := resource.List{Items: []resource.Resource{m, later}}
		start := time.Now()

		inv, err := ctrl.apply(t.Context(), zap.NewNop(), mapper, dyn, manifests, object.ObjMetadataSet{meta})
		require.NoError(t, err)
		require.Len(t, inv, 2)
		require.Zero(t, time.Since(start))

		for _, action := range dyn.Actions() {
			require.Equal(t, "namespaces", action.GetResource().Resource)
		}

		dyn.ClearActions()

		_, err = ctrl.apply(t.Context(), zap.NewNop(), mapper, dyn, manifests, inv)
		require.NoError(t, err)
		require.Empty(t, dyn.Actions(), "nothing is new, so there is nothing to ask the API server")
	})
}

func TestReadyManifestsStopAtMissingDownload(t *testing.T) {
	cfg := k8s.NewExtraManifestsConfig()
	cfg.TypedSpec().ExtraManifests = []k8s.ExtraManifest{
		{Name: "cni", Priority: "05"},
		{Name: "z", Priority: "99.00000000"},
		{Name: "failed", Priority: "99.00000001"},
		{Name: "a", Priority: "99.00000002"},
	}

	builtin := k8s.NewManifest(k8s.ControlPlaneNamespaceName, "00-kubelet-bootstrapping-token")
	legacy := k8s.NewManifest(k8s.ControlPlaneNamespaceName, "99-legacy")
	first := k8s.NewManifest(k8s.ControlPlaneNamespaceName, "99.00000000-z")
	failed := k8s.NewManifest(k8s.ControlPlaneNamespaceName, "99.00000001-failed")
	last := k8s.NewManifest(k8s.ControlPlaneNamespaceName, "99.00000002-a")
	stale := k8s.NewManifest(k8s.ControlPlaneNamespaceName, "99.00000003-removed-from-the-configuration")

	for _, tc := range []struct {
		name            string
		manifests       []resource.Resource
		cfg             *k8s.ExtraManifestsConfig
		expected        []resource.Resource
		expectedMissing string
	}{
		{"everything is there", []resource.Resource{builtin, first, failed, last}, cfg, []resource.Resource{builtin, first, failed, last}, ""},
		{"a download failed", []resource.Resource{builtin, first, last}, cfg, []resource.Resource{builtin, first}, "99.00000001-failed"},
		{"a manifest left the configuration", []resource.Resource{first, failed, last, stale}, cfg, []resource.Resource{first, failed, last}, ""},
		{"the order is off", []resource.Resource{builtin, legacy}, k8s.NewExtraManifestsConfig(), []resource.Resource{builtin, legacy}, ""},
		{"there is no configuration", []resource.Resource{builtin, legacy, first}, nil, []resource.Resource{builtin, legacy}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ready, missing := readyManifests(tc.manifests, tc.cfg)
			require.Equal(t, tc.expected, ready)
			require.Equal(t, tc.expectedMissing, missing)
		})
	}
}
