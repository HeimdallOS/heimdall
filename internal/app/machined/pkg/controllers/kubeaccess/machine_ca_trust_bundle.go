// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package kubeaccess

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"go.uber.org/zap"
	certificatesv1 "k8s.io/api/certificates/v1"
	certificatesv1beta1 "k8s.io/api/certificates/v1beta1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	clientgo "k8s.io/client-go/kubernetes"

	"github.com/siderolabs/talos/pkg/machinery/constants"
)

// trustBundle hides the version of the ClusterTrustBundle API.
type trustBundle interface {
	// ensure returns a reason when the bundle can't be published for now.
	ensure(ctx context.Context, logger *zap.Logger, bundle string) (string, error)
	remove(ctx context.Context, logger *zap.Logger) error
}

// newTrustBundle returns nil if kube-apiserver does not serve ClusterTrustBundle.
//
// It asks kube-apiserver, as the version in the machine configuration may not run yet.
func newTrustBundle(client clientgo.Interface) (trustBundle, error) {
	for _, version := range []struct {
		name   string
		create func() trustBundle
	}{
		{
			name: certificatesv1.SchemeGroupVersion.String(),
			create: func() trustBundle {
				return &versionedTrustBundle[certificatesv1.ClusterTrustBundle]{
					client: client.CertificatesV1().ClusterTrustBundles(),
					fields: func(object *certificatesv1.ClusterTrustBundle) (*metav1.ObjectMeta, *string) {
						return &object.ObjectMeta, &object.Spec.TrustBundle
					},
				}
			},
		},
		{
			name: certificatesv1beta1.SchemeGroupVersion.String(),
			create: func() trustBundle {
				return &versionedTrustBundle[certificatesv1beta1.ClusterTrustBundle]{
					client: client.CertificatesV1beta1().ClusterTrustBundles(),
					fields: func(object *certificatesv1beta1.ClusterTrustBundle) (*metav1.ObjectMeta, *string) {
						return &object.ObjectMeta, &object.Spec.TrustBundle
					},
				}
			},
		},
	} {
		resources, err := client.Discovery().ServerResourcesForGroupVersion(version.name)
		if apierrors.IsNotFound(err) {
			continue
		}

		if err != nil {
			return nil, fmt.Errorf("error listing resources of %s: %w", version.name, err)
		}

		if slices.ContainsFunc(resources.APIResources, func(resource metav1.APIResource) bool { return resource.Name == "clustertrustbundles" }) {
			return version.create(), nil
		}
	}

	return nil, nil
}

type trustBundleClient[T any] interface {
	Get(ctx context.Context, name string, opts metav1.GetOptions) (*T, error)
	Create(ctx context.Context, object *T, opts metav1.CreateOptions) (*T, error)
	Update(ctx context.Context, object *T, opts metav1.UpdateOptions) (*T, error)
	Delete(ctx context.Context, name string, opts metav1.DeleteOptions) error
}

type versionedTrustBundle[T any] struct {
	client trustBundleClient[T]
	fields func(*T) (*metav1.ObjectMeta, *string)
}

func (b *versionedTrustBundle[T]) ensure(ctx context.Context, logger *zap.Logger, bundle string) (string, error) {
	existing, err := b.client.Get(ctx, constants.KubernetesMachineCATrustBundleName, metav1.GetOptions{})
	if err != nil && !apierrors.IsNotFound(err) {
		return "", fmt.Errorf("error getting ClusterTrustBundle: %w", err)
	}

	if err != nil {
		object := new(T)
		meta, content := b.fields(object)

		meta.Name = constants.KubernetesMachineCATrustBundleName
		meta.Labels = maps.Clone(machineCALabels)
		meta.Annotations = map[string]string{machineCADescriptionAnnotation: machineCADescription}
		*content = bundle

		if _, err = b.client.Create(ctx, object, metav1.CreateOptions{}); err != nil {
			return "", fmt.Errorf("error creating ClusterTrustBundle: %w", err)
		}

		logger.Info("published machine CA in a ClusterTrustBundle")

		return "", nil
	}

	meta, content := b.fields(existing)

	if ownsMachineCA(meta) && *content == bundle {
		return "", nil
	}

	if !ownsMachineCA(meta) {
		// as for the ConfigMaps, the name is reserved
		logger.Warn("taking over a ClusterTrustBundle without the labels of the machine CA")

		if meta.Labels == nil {
			meta.Labels = map[string]string{}
		}

		maps.Copy(meta.Labels, machineCALabels)
	}

	*content = bundle

	if _, err = b.client.Update(ctx, existing, metav1.UpdateOptions{}); err != nil {
		return "", fmt.Errorf("error updating ClusterTrustBundle: %w", err)
	}

	logger.Info("updated machine CA in the ClusterTrustBundle")

	return "", nil
}

func (b *versionedTrustBundle[T]) remove(ctx context.Context, logger *zap.Logger) error {
	existing, err := b.client.Get(ctx, constants.KubernetesMachineCATrustBundleName, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil
	}

	if err != nil {
		return fmt.Errorf("error getting ClusterTrustBundle: %w", err)
	}

	meta, _ := b.fields(existing)
	if !ownsMachineCA(meta) {
		return nil
	}

	err = b.client.Delete(ctx, meta.Name, metav1.DeleteOptions{Preconditions: metav1.NewUIDPreconditions(string(meta.UID))})
	if err != nil && !apierrors.IsNotFound(err) && !apierrors.IsConflict(err) {
		return fmt.Errorf("error deleting ClusterTrustBundle: %w", err)
	}

	logger.Info("deleted the ClusterTrustBundle with the machine CA")

	return nil
}

func ownsMachineCA(meta *metav1.ObjectMeta) bool {
	return labels.SelectorFromSet(machineCALabels).Matches(labels.Set(meta.Labels))
}

// publishTrustBundle returns a reason when the bundle can't be published for now.
func publishTrustBundle(ctx context.Context, logger *zap.Logger, client clientgo.Interface, bundle string) (string, error) {
	var reason string

	err := retryOnConflict(func() error {
		target, err := newTrustBundle(client)
		if err != nil {
			return err
		}

		if target == nil {
			// this is also the case until kube-apiserver has restarted with the feature gates
			reason = "kube-apiserver does not serve ClusterTrustBundle"

			return nil
		}

		reason, err = target.ensure(ctx, logger, bundle)

		return err
	})
	if err != nil {
		return "", fmt.Errorf("error publishing machine CA in a ClusterTrustBundle: %w", err)
	}

	return reason, nil
}

func deleteTrustBundle(ctx context.Context, logger *zap.Logger, client clientgo.Interface) error {
	target, err := newTrustBundle(client)
	if err != nil || target == nil {
		return err
	}

	return target.remove(ctx, logger)
}
