// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package nodeapi

import (
	"context"
	"fmt"
	"time"

	"go.uber.org/zap"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/util/validation/field"

	"github.com/siderolabs/talos/pkg/machinery/api/common"
)

// imagePullAnswerTimeout bounds how long a create request waits for the pull. It stays below
// forwardTimeout, so that the control plane which forwarded the request still gets the answer.
var imagePullAnswerTimeout = 12 * time.Second

// imagePullRun is how long a pull may go on once the request has returned.
const imagePullRun = 30 * time.Minute

// imageNamespaces are the values of spec.namespace, with the same meaning as the flag --namespace of
// talosctl image pull.
var imageNamespaces = map[string]*common.ContainerdInstance{
	"cri":    {Driver: common.ContainerDriver_CRI, Namespace: common.ContainerdNamespace_NS_CRI},
	"system": {Driver: common.ContainerDriver_CRI, Namespace: common.ContainerdNamespace_NS_SYSTEM},
}

// createImagePull checks an ImagePull and, unless it is a dry run, pulls the image on this node.
func (l *local) createImagePull(ctx context.Context, k *kind, body []byte, dryRun bool) (object, error) {
	var pull ImagePull

	if err := decodeAction(k, body, &pull); err != nil {
		return nil, err
	}

	inst, err := validateImagePull(k, &pull)
	if err != nil {
		return nil, err
	}

	spec := pull.Spec

	if err := l.checkTarget(ctx, k, pull.Name, spec.NodeName); err != nil {
		return nil, err
	}

	pull.Labels = map[string]string{NodeLabel: spec.NodeName}

	if dryRun {
		pull.Status.Phase = PhaseDryRun
		pull.Status.Message = fmt.Sprintf("node %s would pull %s", spec.NodeName, spec.Image)

		return toObject(pull)
	}

	pending, err := l.startImagePull(inst, spec.Image)
	if err != nil {
		return nil, apierrors.NewBadRequest(fmt.Sprintf("node %s could not pull %s: %s", spec.NodeName, spec.Image, err))
	}

	pull.Status.Phase = PhaseAccepted
	pull.Status.Message = fmt.Sprintf("node %s pulled %s", spec.NodeName, spec.Image)

	if pending {
		pull.Status.Message = fmt.Sprintf("node %s is still pulling %s; a failed pull is written to the log of the nodeapi service", spec.NodeName, spec.Image)
	}

	return toObject(pull)
}

// startImagePull pulls the image and waits for the end of the pull for imagePullAnswerTimeout. A pull
// that takes longer goes on in the background, and pending is true.
func (l *local) startImagePull(inst *common.ContainerdInstance, ref string) (pending bool, err error) {
	done := make(chan error, 1)

	go func() {
		// the pull must not stop when the client disconnects or the request times out
		ctx, cancel := context.WithTimeout(context.Background(), imagePullRun)
		defer cancel()

		done <- l.machine.PullImage(ctx, inst, ref)
	}()

	timer := time.NewTimer(imagePullAnswerTimeout)
	defer timer.Stop()

	select {
	case err = <-done:
		return false, err
	case <-timer.C:
		go func() {
			if err := <-done; err != nil {
				l.logger.Warn("image pull failed after its request returned", zap.String("image", ref), zap.Error(err))
			}
		}()

		return true, nil
	}
}

// validateImagePull checks the fields of an ImagePull and returns the containerd instance to pull into.
func validateImagePull(k *kind, pull *ImagePull) (*common.ContainerdInstance, error) {
	errs := checkActionMeta(k, pull.TypeMeta, &pull.ObjectMeta, pull.Spec.NodeName)

	if pull.Spec.Image == "" {
		errs = append(errs, field.Required(field.NewPath("spec", "image"), "name the image, such as docker.io/library/nginx:1.25"))
	}

	if pull.Spec.Namespace == "" {
		pull.Spec.Namespace = "cri"
	}

	inst, ok := imageNamespaces[pull.Spec.Namespace]
	if !ok {
		errs = append(errs, field.NotSupported(field.NewPath("spec", "namespace"), pull.Spec.Namespace, []string{"cri", "system"}))
	}

	if len(errs) > 0 {
		return nil, errInvalid(k, pull.Name, errs)
	}

	return inst, nil
}
