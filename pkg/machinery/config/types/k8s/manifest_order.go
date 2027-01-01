// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package k8s

import (
	"errors"
	"fmt"

	"github.com/siderolabs/talos/pkg/machinery/config/config"
	"github.com/siderolabs/talos/pkg/machinery/config/internal/registry"
	"github.com/siderolabs/talos/pkg/machinery/config/types/meta"
	"github.com/siderolabs/talos/pkg/machinery/config/validation"
)

//docgen:jsonschema

// KubeManifestOrderConfig defines the KubeManifestOrderConfig configuration name.
const KubeManifestOrderConfig = "KubeManifestOrderConfig"

func init() {
	registry.Register(KubeManifestOrderConfig, func(version string) config.Document {
		switch version {
		case "v1alpha1": //nolint:goconst
			return &KubeManifestOrderConfigV1Alpha1{}
		default:
			return nil
		}
	})
}

// Check interfaces.
var (
	_ config.K8sManifestOrderConfig = &KubeManifestOrderConfigV1Alpha1{}
	_ config.Validator              = &KubeManifestOrderConfigV1Alpha1{}
)

// KubeManifestOrderConfigV1Alpha1 is a manifest order config document.
//
//	description: |
//	  KubeManifestOrderConfig makes the control plane apply the listed bootstrap manifests one after another.
//
//	  Without this document, the control plane applies all objects of all bootstrap manifests in one pass:
//	  first the namespaces, then the CustomResourceDefinitions (CRDs), then everything else.
//	  An object whose kind a CRD in the same pass defines can fail, because the API server may not serve the new kind yet.
//
//	  With this document, the control plane first applies the default manifests and all manifests that are not listed, as it does without the document.
//	  Then it applies the listed manifests in the order of the list, and the objects of each manifest in the order of the file.
//	  After it creates a CRD, it waits up to one minute until the API server reports the CRD as established, and only then applies the next object.
//	  It stops at the first listed manifest that it cannot download or apply, and tries again later.
//	  Within one manifest, a namespace or a CRD has to come before the objects that use it.
//
//	  `talosctl upgrade-k8s` does not follow the order yet: it applies all manifests in one pass.
//
//	  A node without support for this document, such as Talos Linux or an older HeimdallOS release, refuses the machine configuration with it.
//	  Remove the document before you roll a node back to such a release.
//	examples:
//	  - value: exampleKubeManifestOrderConfigV1Alpha1()
//	alias: KubeManifestOrderConfig
//	schemaRoot: true
//	schemaMeta: v1alpha1/KubeManifestOrderConfig
type KubeManifestOrderConfigV1Alpha1 struct {
	meta.Meta `yaml:",inline"`

	//   description: |
	//     The names of the manifests to apply in order.
	//
	//     A name is the `name` of a `KubeInlineManifestConfig` or a `KubeExternalManifestConfig` document,
	//     or the `name` of an entry of `.cluster.inlineManifests`.
	//     The URLs in `.cluster.extraManifests` and in `.cluster.network.cni.urls` have no name and cannot be listed.
	//     Each name has to belong to exactly one manifest and can be listed once.
	//
	//     A patch replaces the whole list.
	//   schemaRequired: true
	OrderedManifests []string `yaml:"manifests" merge:"replace"`
}

// NewKubeManifestOrderConfigV1Alpha1 creates a new KubeManifestOrderConfig config document.
func NewKubeManifestOrderConfigV1Alpha1() *KubeManifestOrderConfigV1Alpha1 {
	return &KubeManifestOrderConfigV1Alpha1{
		MetaAPIVersion: "v1alpha1",
		MetaKind:       KubeManifestOrderConfig,
	}
}

func exampleKubeManifestOrderConfigV1Alpha1() *KubeManifestOrderConfigV1Alpha1 {
	cfg := NewKubeManifestOrderConfigV1Alpha1()
	cfg.OrderedManifests = []string{"cilium-crds", "cilium", "network-policies"}

	return cfg
}

// Clone implements config.Document interface.
func (s *KubeManifestOrderConfigV1Alpha1) Clone() config.Document {
	return s.DeepCopy()
}

// Validate implements config.Validator interface.
//
// Whether every name belongs to exactly one manifest depends on the other documents, so the container checks that.
func (s *KubeManifestOrderConfigV1Alpha1) Validate(validation.RuntimeMode, ...validation.Option) ([]string, error) {
	if len(s.OrderedManifests) == 0 {
		return nil, errors.New(".manifests must list at least one manifest name")
	}

	var errs error

	listed := make(map[string]struct{}, len(s.OrderedManifests))

	for _, name := range s.OrderedManifests {
		if name == "" {
			errs = errors.Join(errs, errors.New(".manifests contains an empty name"))

			continue
		}

		if _, duplicate := listed[name]; duplicate {
			errs = errors.Join(errs, fmt.Errorf("manifest %q is listed more than once in .manifests, list it once", name))

			continue
		}

		listed[name] = struct{}{}
	}

	return nil, errs
}

// Manifests implements config.K8sManifestOrderConfig interface.
func (s *KubeManifestOrderConfigV1Alpha1) Manifests() []string {
	return s.OrderedManifests
}
