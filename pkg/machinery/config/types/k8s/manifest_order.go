// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package k8s

import (
	"errors"
	"fmt"

	"github.com/siderolabs/talos/pkg/machinery/config/config"
	"github.com/siderolabs/talos/pkg/machinery/config/container"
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
	_ config.K8sManifestOrderConfig    = &KubeManifestOrderConfigV1Alpha1{}
	_ config.Validator                 = &KubeManifestOrderConfigV1Alpha1{}
	_ container.ControlplaneOnlyConfig = &KubeManifestOrderConfigV1Alpha1{}
)

// KubeManifestOrderConfigV1Alpha1 is a manifest order config document.
//
//	description: |
//	  KubeManifestOrderConfig applies manifests in the order of a list.
//
//	  The default manifests and the ones that are not in the list are applied first.
//	  The listed ones follow one after another, and the objects of a manifest in the order of the file.
//	  After each new CustomResourceDefinition the node waits up to one minute until the API server has established it.
//	  At the first manifest that cannot be downloaded or applied the node stops, and it tries again until it succeeds.
//
//	  Without this document the node creates all namespaces first, then all CustomResourceDefinitions, and does not wait.
//
//	  Use the same document on all control plane nodes.
//	  `talosctl upgrade-k8s` does not follow the order yet.
//	examples:
//	  - value: exampleKubeManifestOrderConfigV1Alpha1()
//	alias: KubeManifestOrderConfig
//	schemaRoot: true
//	schemaMeta: v1alpha1/KubeManifestOrderConfig
type KubeManifestOrderConfigV1Alpha1 struct {
	meta.Meta `yaml:",inline"`

	//   description: |
	//     The names of the manifests, in the order in which they are applied.
	//
	//     A name belongs to a KubeExternalManifestConfig, a KubeInlineManifestConfig or an entry of `cluster.inlineManifests`.
	//     The URLs in `cluster.extraManifests` have no name. Use a KubeExternalManifestConfig for a URL in this list.
	//
	//     A patch replaces the whole list.
	//   schemaRequired: true
	ManifestNames []string `yaml:"manifests" merge:"replace"`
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
	cfg.ManifestNames = []string{"cilium-crds", "cilium", "network-policies"}

	return cfg
}

// Clone implements config.Document interface.
func (s *KubeManifestOrderConfigV1Alpha1) Clone() config.Document {
	return s.DeepCopy()
}

// Validate implements config.Validator interface.
func (s *KubeManifestOrderConfigV1Alpha1) Validate(validation.RuntimeMode, ...validation.Option) ([]string, error) {
	if len(s.ManifestNames) == 0 {
		return nil, errors.New(".manifests must name at least one manifest")
	}

	var errs error

	seen := map[string]struct{}{}

	for _, name := range s.ManifestNames {
		if _, ok := seen[name]; ok {
			errs = errors.Join(errs, fmt.Errorf("manifest %q is in .manifests more than once", name))
		}

		seen[name] = struct{}{}
	}

	return nil, errs
}

// ManifestOrder implements config.K8sManifestOrderConfig interface.
func (s *KubeManifestOrderConfigV1Alpha1) ManifestOrder() []string {
	return s.ManifestNames
}

// ControlplaneOnlyDocument implements container.ControlplaneOnlyConfig interface.
func (s *KubeManifestOrderConfigV1Alpha1) ControlplaneOnlyDocument() {}
