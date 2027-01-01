// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package k8s

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cosi-project/runtime/pkg/controller"
	"github.com/cosi-project/runtime/pkg/resource"
	"github.com/cosi-project/runtime/pkg/state"
	"github.com/cosi-project/runtime/pkg/state/impl/inmem"
	"github.com/siderolabs/gen/xslices"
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
  network:
    cni:
      name: custom
      urls: [https://example.org/cni]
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

	_, enabled := clusterManifests(legacy, legacy.Documents(), manifestNamer{})
	require.False(t, enabled)

	cfg, err := configloader.NewFromBytes([]byte(source))
	require.NoError(t, err)

	manifests, enabled := clusterManifests(cfg, cfg.Documents(), manifestNamer{})
	require.True(t, enabled)

	names := make([]string, 0, len(manifests))

	for _, m := range manifests {
		names = append(names, m.Name)
		require.Equal(t, "99", m.Priority, "the setting must not change the IDs, or a node keeps two copies of a manifest")
	}

	require.Equal(t, []string{"https://example.org/cni", "https://example.org/z", "https://example.org/a", "z", "a", "last-inline", "last-external"}, names)
}

// talosctl upgrade-k8s deletes objects that are in no manifest of the node. If the setting gave an ID
// other contents, a failed download could delete the CNI.
func TestOrderSettingKeepsContentsOfEveryManifest(t *testing.T) {
	const source = `version: v1alpha1
cluster:
  extraManifests:
    - http://host/render?file=extra
    - http://host/render?file=other
    - http://host/render?file=extra
  network:
    cni:
      name: custom
      urls: [http://host/render?file=cni]
  inlineManifests:
    - name: twice
      contents: from the main document
---
apiVersion: v1alpha1
kind: KubeInlineManifestConfig
name: twice
manifest: from a document of its own
---
apiVersion: v1alpha1
kind: KubeExternalManifestConfig
name: twice
url: https://example.org/external
`

	contents := func(source string) (map[string]string, []string) {
		cfg, err := configloader.NewFromBytes([]byte(source))
		require.NoError(t, err)

		manifests, _ := clusterManifests(cfg, cfg.Documents(), manifestNamer{})
		result := map[string]string{}
		order := make([]string, 0, len(manifests))

		// The controller writes one manifest after another, so the last one with the same ID wins.
		for _, m := range manifests {
			result[m.ManifestID()] = m.URL + m.InlineManifest
			order = append(order, m.URL+m.InlineManifest)
		}

		return result, order
	}

	off, _ := contents(source)
	on, order := contents(strings.Replace(source, "cluster:\n", "cluster:\n  orderedManifests: true\n", 1))

	require.Equal(t, off, on)
	require.Equal(t, []string{
		"http://host/render?file=cni", "http://host/render?file=extra", "http://host/render?file=other", "from the main document",
		"from a document of its own", "https://example.org/external",
	}, order)
}

func TestPatchCanTurnOffOrderedManifests(t *testing.T) {
	patches, err := configpatcher.LoadPatches([]string{"cluster:\n  orderedManifests: false\n"})
	require.NoError(t, err)

	base := configpatcher.WithBytes([]byte("version: v1alpha1\ncluster:\n  orderedManifests: true\n"))
	result, err := configpatcher.Apply(base, patches)
	require.NoError(t, err)

	cfg, err := result.Config()
	require.NoError(t, err)

	_, enabled := clusterManifests(cfg, cfg.Documents(), manifestNamer{})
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
		crd := testManifest(t, "99-z-definition", crdYAML)
		widget := testManifest(t, "99-a-widget", widgetYAML)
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

			return true, crdWithCondition("Established", "True", ""), nil
		})

		ctrl := &ManifestApplyController{}
		manifests := bootstrapManifests{ordered: []resource.Resource{crd, widget}}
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

	objects := defaultObjects([]resource.Resource{m})
	require.Len(t, objects, 3)
	require.Equal(t, "Namespace", objects[0].GetKind())
	require.Equal(t, "CustomResourceDefinition", objects[1].GetKind())
	require.Equal(t, "ConfigMap", objects[2].GetKind())
}

const namespaceYAML = "apiVersion: v1\nkind: Namespace\nmetadata:\n  name: later\n"

var namespaceResource = &metav1.APIResourceList{GroupVersion: "v1", APIResources: []metav1.APIResource{{Name: "namespaces", Kind: "Namespace"}}}

func crdWithCondition(kind, status, message string) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"status": map[string]any{"conditions": []any{map[string]any{"type": kind, "status": status, "message": message}}},
	}}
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
		m := testManifest(t, "99-definitions", crdYAML)
		dyn := fake.NewSimpleDynamicClient(runtime.NewScheme(), k8sadapter.Manifest(m).Objects()[0])
		mapper := newMapper()
		ctrl := &ManifestApplyController{}
		manifests := bootstrapManifests{ordered: []resource.Resource{m, testManifest(t, "99-dependent", widgetYAML)}}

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
		m := testManifest(t, "99-definitions", crdYAML)
		meta, err := object.RuntimeToObjMeta(k8sadapter.Manifest(m).Objects()[0])
		require.NoError(t, err)

		later := testManifest(t, "99-later", namespaceYAML)
		dyn := fake.NewSimpleDynamicClient(runtime.NewScheme())
		dyn.PrependReactor("patch", "*", func(clienttesting.Action) (bool, runtime.Object, error) {
			return true, &unstructured.Unstructured{}, nil
		})

		mapper := newMapper(namespaceResource)
		ctrl := &ManifestApplyController{}
		manifests := bootstrapManifests{ordered: []resource.Resource{m, later}}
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

// A definition from the cloud provider is awaited, and an object that lacks its definition does not
// hold back the ordered manifests, which can contain that definition.
func TestOrderedManifestsFollowIncompleteCloudProvider(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		provider := testManifest(t, "30-provider", crdYAML+"---\n"+strings.ReplaceAll(widgetYAML, "example.org", "missing.org"))
		later := testManifest(t, "99-later", namespaceYAML)
		dyn := fake.NewSimpleDynamicClient(runtime.NewScheme())

		var applied []string

		dyn.PrependReactor("patch", "*", func(action clienttesting.Action) (bool, runtime.Object, error) {
			applied = append(applied, action.GetResource().Resource)

			return true, &unstructured.Unstructured{}, nil
		})
		dyn.PrependReactor("get", "customresourcedefinitions", func(clienttesting.Action) (bool, runtime.Object, error) {
			return len(applied) > 0, crdWithCondition("NamesAccepted", "False", `"WidgetList" is already in use`), nil
		})

		mapper := newMapper(namespaceResource)
		ctrl := &ManifestApplyController{}
		inv, err := ctrl.apply(t.Context(), zap.NewNop(), mapper, dyn, bootstrapManifests{
			sorted: []resource.Resource{provider}, ordered: []resource.Resource{later},
		}, nil)

		require.ErrorContains(t, err, "missing.org")
		require.ErrorContains(t, err, `NamesAccepted is False: "WidgetList" is already in use`)
		require.Equal(t, []string{"customresourcedefinitions", "namespaces"}, applied)
		require.Len(t, inv, 1, "the definition is not established, so the next attempt waits for it again")
		require.Equal(t, "later", inv[0].Name)
	})
}

// The namespace of a cloud provider object can come from the ordered manifests.
func TestOrderedManifestsCanCreateNamespaceOfCloudProvider(t *testing.T) {
	provider := testManifest(t, "30-provider", "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: settings, namespace: later}\n")
	dyn := fake.NewSimpleDynamicClient(runtime.NewScheme())
	created := false

	dyn.PrependReactor("patch", "configmaps", func(clienttesting.Action) (bool, runtime.Object, error) {
		if !created {
			return true, nil, apierrors.NewNotFound(schema.GroupResource{Resource: "namespaces"}, "later")
		}

		return true, &unstructured.Unstructured{}, nil
	})
	dyn.PrependReactor("patch", "namespaces", func(clienttesting.Action) (bool, runtime.Object, error) {
		created = true

		return true, &unstructured.Unstructured{}, nil
	})

	manifests := bootstrapManifests{
		sorted: []resource.Resource{provider}, ordered: []resource.Resource{testManifest(t, "99-later", namespaceYAML)},
	}
	mapper := newMapper(&metav1.APIResourceList{GroupVersion: "v1", APIResources: []metav1.APIResource{
		{Name: "namespaces", Kind: "Namespace"},
		{Name: "configmaps", Kind: "ConfigMap", Namespaced: true},
	}})
	ctrl := &ManifestApplyController{}

	inv, err := ctrl.apply(t.Context(), zap.NewNop(), mapper, dyn, manifests, nil)
	require.ErrorContains(t, err, `"later" not found`)
	require.Len(t, inv, 1)

	inv, err = ctrl.apply(t.Context(), zap.NewNop(), mapper, dyn, manifests, inv)
	require.NoError(t, err)
	require.Len(t, inv, 2)
}

// The advice to correct the CRD must not follow an error that has nothing to do with it.
func TestInterruptedWaitDoesNotBlameCRD(t *testing.T) {
	dyn := fake.NewSimpleDynamicClient(runtime.NewScheme())
	dyn.PrependReactor("get", "customresourcedefinitions", func(clienttesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("connection refused")
	})

	err := waitForCRD(t.Context(), dyn, k8sadapter.Manifest(testManifest(t, "99-definition", crdYAML)).Objects()[0])

	require.ErrorContains(t, err, "connection refused")
	require.NotContains(t, err.Error(), "correct or remove it")
}

// The first ordered manifest can still be missing when the cloud provider is applied.
func TestCloudProviderCRDsAreAwaitedBeforeTheFirstOrderedManifest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dyn := fake.NewSimpleDynamicClient(runtime.NewScheme(), k8sadapter.Manifest(testManifest(t, "30-provider", crdYAML)).Objects()[0])

		inv, err := (&ManifestApplyController{}).apply(t.Context(), zap.NewNop(), newMapper(), dyn, bootstrapManifests{
			sorted: []resource.Resource{testManifest(t, "30-provider", crdYAML)}, missing: "99-first",
		}, nil)

		require.ErrorContains(t, err, "was not established")
		require.Empty(t, inv)
	})
}

// Shortly before the timeout the client refuses to send another request, and that error is not a timeout.
func TestRejectedCRDKeepsItsReason(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dyn := fake.NewSimpleDynamicClient(runtime.NewScheme())
		requests := 0

		dyn.PrependReactor("get", "customresourcedefinitions", func(clienttesting.Action) (bool, runtime.Object, error) {
			requests++
			if requests > 1 {
				return true, nil, errors.New("client rate limiter: would exceed context deadline")
			}

			return true, crdWithCondition("NamesAccepted", "False", `"WidgetList" is already in use`), nil
		})

		err := waitForCRD(t.Context(), dyn, k8sadapter.Manifest(testManifest(t, "99-definition", crdYAML)).Objects()[0])

		require.ErrorContains(t, err, `NamesAccepted is False: "WidgetList" is already in use`)
	})
}

func TestUnreachableAPIServerKeepsInventory(t *testing.T) {
	dyn := fake.NewSimpleDynamicClient(runtime.NewScheme())
	dyn.PrependReactor("get", "*", func(clienttesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("connection refused")
	})

	applied := object.ObjMetadataSet{{Name: "applied-earlier"}}
	ctrl := &ManifestApplyController{}
	inv, err := ctrl.apply(t.Context(), zap.NewNop(), newMapper(namespaceResource), dyn, bootstrapManifests{
		sorted:  []resource.Resource{testManifest(t, "30-provider", namespaceYAML)},
		ordered: []resource.Resource{testManifest(t, "99-later", namespaceYAML)},
	}, applied)

	require.ErrorContains(t, err, "connection refused")
	require.Equal(t, applied, inv)
	require.Len(t, dyn.Actions(), 1, "there is no point in trying the other manifests")
}

func TestReadManifests(t *testing.T) {
	const builtin = "00-kubelet-bootstrapping-token"

	list := []k8s.ExtraManifest{
		{Name: "provider", Priority: "30"},
		{Name: "z", Priority: "99"},
		{Name: "b", Priority: "99"},
		{Name: "a", Priority: "99"},
	}

	for _, tc := range []struct {
		name            string
		manifests       []string
		cfg             *k8s.ExtraManifestsConfigSpec
		sorted, ordered []string
		missing         string
	}{
		{
			name:      "everything is there",
			manifests: []string{"99-a", "99-b", "99-z", "30-provider", builtin},
			cfg:       &k8s.ExtraManifestsConfigSpec{ExtraManifests: list, Ordered: true},
			sorted:    []string{builtin, "30-provider"}, ordered: []string{"99-z", "99-b", "99-a"},
		},
		{
			name:      "a download failed",
			manifests: []string{"99-a", "99-z", builtin},
			cfg:       &k8s.ExtraManifestsConfigSpec{ExtraManifests: list, Ordered: true},
			sorted:    []string{builtin}, ordered: []string{"99-z"}, missing: "99-b",
		},
		{
			name:      "a manifest left the configuration",
			manifests: []string{"99-a", "99-b", "99-removed", "99-z"},
			cfg:       &k8s.ExtraManifestsConfigSpec{ExtraManifests: list, Ordered: true},
			ordered:   []string{"99-z", "99-b", "99-a"},
		},
		{
			name:      "the order is off",
			manifests: []string{"99-z", "99-a", "99-removed", builtin},
			cfg:       &k8s.ExtraManifestsConfigSpec{ExtraManifests: list},
			sorted:    []string{builtin, "99-a", "99-removed", "99-z"},
		},
		{
			name:      "there is no configuration",
			manifests: []string{"99-z", "99-a"},
			sorted:    []string{"99-a", "99-z"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resources := state.WrapCore(inmem.NewState())

			for _, id := range tc.manifests {
				require.NoError(t, resources.Create(t.Context(), k8s.NewManifest(k8s.ControlPlaneNamespaceName, id)))
			}

			if tc.cfg != nil {
				cfg := k8s.NewExtraManifestsConfig()
				*cfg.TypedSpec() = *tc.cfg

				require.NoError(t, resources.Create(t.Context(), cfg))
			}

			manifests, err := readManifests(t.Context(), resources)
			require.NoError(t, err)
			require.Equal(t, tc.sorted, ids(manifests.sorted))
			require.Equal(t, tc.ordered, ids(manifests.ordered))
			require.Equal(t, tc.missing, manifests.missing)
		})
	}
}

func ids(manifests []resource.Resource) []string {
	return xslices.Map(manifests, func(manifest resource.Resource) string { return manifest.Metadata().ID() })
}

// The order can change without a change in any manifest.
func TestManifestApplyFollowsTheList(t *testing.T) {
	require.True(t, slices.ContainsFunc((&ManifestApplyController{}).Inputs(), func(input controller.Input) bool {
		return input.Type == k8s.ExtraManifestsConfigType
	}))
}
