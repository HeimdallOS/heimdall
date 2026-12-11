// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package nodeapi

import (
	"errors"
	"fmt"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/validation/field"
)

func groupResource(k *kind) schema.GroupResource {
	return schema.GroupResource{Group: Group, Resource: k.Plural}
}

func groupKind(k *kind) schema.GroupKind {
	return schema.GroupKind{Group: Group, Kind: k.Kind}
}

func errNotFound(k *kind, name string) error {
	return apierrors.NewNotFound(groupResource(k), name)
}

func errMethodNotSupported(k *kind, verb string) error {
	return apierrors.NewMethodNotSupported(groupResource(k), verb)
}

func errInvalid(k *kind, name string, errs field.ErrorList) error {
	return apierrors.NewInvalid(groupKind(k), name, errs)
}

// statusOf converts an error to the Status object a Kubernetes client expects.
func statusOf(err error) *metav1.Status {
	var apiStatus apierrors.APIStatus

	if errors.As(err, &apiStatus) {
		status := apiStatus.Status()

		return &status
	}

	status := apierrors.NewInternalError(err).ErrStatus

	status.Message = err.Error()

	return &status
}

// errUnavailable is returned when a node or the Kubernetes API cannot be reached.
func errUnavailable(format string, args ...any) error {
	return apierrors.NewServiceUnavailable(fmt.Sprintf(format, args...))
}
