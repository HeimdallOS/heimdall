// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package k8s

import (
	"errors"
	"fmt"
	"regexp"
	"slices"

	"github.com/siderolabs/go-pointer"

	"github.com/siderolabs/talos/pkg/machinery/config/config"
	"github.com/siderolabs/talos/pkg/machinery/config/internal/registry"
	"github.com/siderolabs/talos/pkg/machinery/config/types/meta"
	"github.com/siderolabs/talos/pkg/machinery/config/validation"
)

//docgen:jsonschema

// KubeMachineCAConfig defines the KubeMachineCAConfig configuration name.
const KubeMachineCAConfig = "KubeMachineCAConfig"

// maxNamespaceLength is the longest name of a Kubernetes namespace.
const maxNamespaceLength = 63

var namespaceRegexp = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)

func init() {
	registry.Register(KubeMachineCAConfig, func(version string) config.Document {
		switch version {
		case "v1alpha1": //nolint:goconst
			return &KubeMachineCAConfigV1Alpha1{}
		default:
			return nil
		}
	})
}

// Check interfaces.
var (
	_ config.K8sMachineCAConfig = &KubeMachineCAConfigV1Alpha1{}
	_ config.Validator          = &KubeMachineCAConfigV1Alpha1{}
)

// KubeMachineCAConfigV1Alpha1 is a machine CA config document.
//
//	description: |
//	  KubeMachineCAConfig publishes the certificates of the machine CA to Kubernetes.
//
//	  Clients in the cluster use them to verify the certificates of the nodes.
//	  Only certificates are published, never keys.
//
//	  The control plane nodes publish them, and without this document they do not.
//	  Worker nodes need the document only for `clusterTrustBundle` with Kubernetes 1.33 to 1.36.
//	examples:
//	  - value: exampleKubeMachineCAConfigV1Alpha1()
//	alias: KubeMachineCAConfig
//	schemaRoot: true
//	schemaMeta: v1alpha1/KubeMachineCAConfig
type KubeMachineCAConfigV1Alpha1 struct {
	meta.Meta `yaml:",inline"`

	//   description: |
	//     Publish the certificates in ConfigMaps.
	MachineCAConfigMap MachineCAConfigMap `yaml:"configMap,omitempty"`
	//   description: |
	//     Publish the certificates in a ClusterTrustBundle named `heimdall-machine-ca`.
	//
	//     One object serves pods in all namespaces.
	//
	//     In Kubernetes 1.33 to 1.36 ClusterTrustBundle is a beta feature and switched off by default.
	//     The node switches it on for kube-apiserver and kubelet, which restarts both once.
	//     Pods can mount the bundle only on nodes which have this document, so add it to the workers too.
	//     Since Kubernetes 1.37 nothing has to be switched on.
	MachineCAClusterTrustBundle *bool `yaml:"clusterTrustBundle,omitempty"`
}

// MachineCAConfigMap describes the ConfigMaps with the certificates of the machine CA.
type MachineCAConfigMap struct {
	//   description: |
	//     The list of Kubernetes namespaces which get a ConfigMap named `machine-ca.crt`.
	//
	//     The key `ca.crt` holds the certificates of all machine CAs the control plane nodes accept.
	//     While the machine CA is rotated, these are both the old and the new one.
	//
	//     A namespace does not have to exist yet: the ConfigMap is created once it does.
	//     The ConfigMap is deleted when the namespace is removed from the list.
	//     The name is reserved in these namespaces: another ConfigMap with this name is overwritten.
	//
	//     Use the same list on all control plane nodes.
	//   schemaRequired: true
	ConfigMapNamespaces []string `yaml:"namespaces"`
}

// NewKubeMachineCAConfigV1Alpha1 creates a new KubeMachineCAConfig config document.
func NewKubeMachineCAConfigV1Alpha1() *KubeMachineCAConfigV1Alpha1 {
	return &KubeMachineCAConfigV1Alpha1{
		MetaAPIVersion: "v1alpha1",
		MetaKind:       KubeMachineCAConfig,
	}
}

func exampleKubeMachineCAConfigV1Alpha1() *KubeMachineCAConfigV1Alpha1 {
	cfg := NewKubeMachineCAConfigV1Alpha1()
	cfg.MachineCAConfigMap.ConfigMapNamespaces = []string{"monitoring"}

	return cfg
}

// Clone implements config.Document interface.
func (s *KubeMachineCAConfigV1Alpha1) Clone() config.Document {
	return s.DeepCopy()
}

// Validate implements config.Validator interface.
func (s *KubeMachineCAConfigV1Alpha1) Validate(validation.RuntimeMode, ...validation.Option) ([]string, error) {
	if len(s.MachineCAConfigMap.ConfigMapNamespaces) == 0 && !s.ClusterTrustBundle() {
		return nil, errors.New("either .configMap.namespaces or .clusterTrustBundle must be set")
	}

	var errs error

	for _, namespace := range s.MachineCAConfigMap.ConfigMapNamespaces {
		if len(namespace) > maxNamespaceLength || !namespaceRegexp.MatchString(namespace) {
			errs = errors.Join(errs, fmt.Errorf("invalid namespace %q in .configMap.namespaces", namespace))
		}
	}

	return nil, errs
}

// ConfigMapNamespaces implements config.K8sMachineCAConfig interface.
//
// A patch applied twice appends the same namespaces again, so duplicates are dropped here.
func (s *KubeMachineCAConfigV1Alpha1) ConfigMapNamespaces() []string {
	return slices.Compact(slices.Sorted(slices.Values(s.MachineCAConfigMap.ConfigMapNamespaces)))
}

// ClusterTrustBundle implements config.K8sMachineCAConfig interface.
func (s *KubeMachineCAConfigV1Alpha1) ClusterTrustBundle() bool {
	return pointer.SafeDeref(s.MachineCAClusterTrustBundle)
}
