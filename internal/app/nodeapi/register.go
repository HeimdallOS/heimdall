// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package nodeapi

import (
	"context"
	"encoding/base64"
	"fmt"
	"time"

	"go.uber.org/zap"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/tools/clientcmd"
)

const (
	// fieldManager owns the objects nodeapi registers.
	fieldManager = "heimdall-nodeapi"
	// registerInterval is how often a control plane repairs the registration, which also
	// updates the CA bundle after the cluster CA rotates.
	registerInterval = 5 * time.Minute
)

// Cluster roles nodeapi registers. They are bound to nobody: an administrator grants them.
const (
	ClusterRoleReader   = Group + ":reader"
	ClusterRoleOperator = Group + ":operator"
	ClusterRoleAdmin    = Group + ":admin"
)

var (
	gvrService     = schema.GroupVersionResource{Version: "v1", Resource: "services"}
	gvrAPIService  = schema.GroupVersionResource{Group: "apiregistration.k8s.io", Version: "v1", Resource: "apiservices"}
	gvrClusterRole = schema.GroupVersionResource{Group: "rbac.authorization.k8s.io", Version: "v1", Resource: "clusterroles"}
)

// registerLoop keeps the API group registered on control plane nodes; other nodes do nothing.
func (s *Server) registerLoop(ctx context.Context) {
	delay := 10 * time.Second

	for {
		controlPlane, err := s.local.isControlPlane(ctx)

		switch {
		case err != nil:
			s.logger.Info("cannot tell whether the node is a control plane node", zap.Error(err))
		case controlPlane:
			if err := s.register(ctx); err != nil {
				s.logger.Info("the node API group is not registered in the cluster yet", zap.Error(err))
			} else {
				delay = registerInterval
			}
		}

		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
	}
}

// clusterRoleRules returns the rules of the ClusterRoles for readers, operators and admins.
func clusterRoleRules() (reader, operator, admin []any) {
	// readRules grants get and list on every resource. Operator-only subresources
	// are protected by requiring "create" on them instead of "get", so that RBAC
	// can deny readers without an explicit deny rule.
	readRules := []any{
		map[string]any{
			"apiGroups": []any{Group},
			"resources": []any{"*"},
			"verbs":     []any{"get", "list"},
		},
	}
	// operatorSubresourceRules grants "create" on the subresources that need the
	// operator role, because they send traffic from the node or expose sensitive data.
	// nodeapi maps GET /…/ping to a SAR for create on diagnostics/ping,
	// so readers (who lack create) get 403 while operators and admins get through.
	operatorSubresourceRules := []any{
		map[string]any{
			"apiGroups": []any{Group},
			"resources": []any{
				resourceDiagnostics + "/" + subresourcePing,
				resourceDiagnostics + "/" + subresourceTraceroute,
				resourceDiagnostics + "/" + subresourceResolve,
			},
			"verbs": []any{"create"},
		},
	}
	// adminSubresourceRules grants "create" on the subresources that need the admin role.
	// An operator could read all Secrets via an etcd snapshot, so snapshot access is
	// restricted to admins only.
	adminSubresourceRules := []any{
		map[string]any{
			"apiGroups": []any{Group},
			"resources": []any{
				resourceEtcdSnapshots + "/" + subresourceSnapshot,
			},
			"verbs": []any{"create"},
		},
	}
	operatorRules := append(append([]any{
		map[string]any{
			"apiGroups": []any{Group},
			"resources": []any{
				resourceReboots,
				resourceImagePulls,
				resourceEtcdAlarmDisarms,
			},
			"verbs": []any{"create"},
		},
	}, operatorSubresourceRules...), readRules...)
	adminRules := append(append(append([]any{
		map[string]any{
			"apiGroups": []any{Group},
			"resources": []any{
				resourceReboots,
				resourceImagePulls,
				resourceEtcdAlarmDisarms,
				resourceEtcdForfeits,
				resourceResets,
				resourceUpgrades,
			},
			"verbs": []any{"create"},
		},
	}, adminSubresourceRules...), operatorSubresourceRules...), readRules...)

	return readRules, operatorRules, adminRules
}

// registrationObjects are the objects which make kube-apiserver serve the group through this
// server: an ExternalName Service pointing to localhost, so that every kube-apiserver reaches
// nodeapi on its own node, the APIService, and the roles to grant.
func registrationObjects(caBundle []byte) []*unstructured.Unstructured {
	labels := map[string]any{"app.kubernetes.io/managed-by": fieldManager}

	readRules, operatorRules, adminRules := clusterRoleRules()

	clusterRole := func(name string, rules []any) *unstructured.Unstructured {
		return &unstructured.Unstructured{Object: map[string]any{
			"apiVersion":  "rbac.authorization.k8s.io/v1",
			"kind":        "ClusterRole",
			fieldMetadata: map[string]any{"name": name, "labels": labels},
			"rules":       rules,
		}}
	}

	return []*unstructured.Unstructured{
		{Object: map[string]any{
			"apiVersion":  "v1",
			"kind":        "Service",
			fieldMetadata: map[string]any{"name": ServiceName, "namespace": ServiceNamespace, "labels": labels},
			"spec": map[string]any{
				"type":         "ExternalName",
				"externalName": "localhost",
				"ports": []any{
					map[string]any{"name": "https", "port": int64(Port), "protocol": "TCP"},
				},
			},
		}},
		{Object: map[string]any{
			"apiVersion":  "apiregistration.k8s.io/v1",
			"kind":        "APIService",
			fieldMetadata: map[string]any{"name": Version + "." + Group, "labels": labels},
			"spec": map[string]any{
				"group":                Group,
				"version":              Version,
				"service":              map[string]any{"namespace": ServiceNamespace, "name": ServiceName, "port": int64(Port)},
				"caBundle":             base64.StdEncoding.EncodeToString(caBundle),
				"groupPriorityMinimum": int64(1000),
				"versionPriority":      int64(15),
			},
		}},
		clusterRole(ClusterRoleReader, readRules),
		clusterRole(ClusterRoleOperator, operatorRules),
		clusterRole(ClusterRoleAdmin, adminRules),
	}
}

func (s *Server) register(ctx context.Context) error {
	root, err := s.creds.kubernetesRoot(ctx)
	if err != nil {
		return err
	}

	res, err := s.creds.adminKubeconfig(ctx)
	if err != nil {
		return err
	}

	config, err := clientcmd.RESTConfigFromKubeConfig([]byte(res))
	if err != nil {
		return fmt.Errorf("the admin kubeconfig of the node is invalid: %w", err)
	}

	client, err := dynamic.NewForConfig(config)
	if err != nil {
		return fmt.Errorf("creating the Kubernetes client: %w", err)
	}

	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()

	for _, obj := range registrationObjects(caBundle(root)) {
		var gvr schema.GroupVersionResource

		switch obj.GetKind() {
		case "Service":
			gvr = gvrService
		case "APIService":
			gvr = gvrAPIService
		default:
			gvr = gvrClusterRole
		}

		ri := client.Resource(gvr)

		var applier dynamic.ResourceInterface = ri
		if ns := obj.GetNamespace(); ns != "" {
			applier = ri.Namespace(ns)
		}

		if _, err := applier.Apply(ctx, obj.GetName(), obj, metav1.ApplyOptions{FieldManager: fieldManager, Force: true}); err != nil {
			return fmt.Errorf("failed to apply %s %s: %w", obj.GetKind(), obj.GetName(), err)
		}
	}

	return nil
}
