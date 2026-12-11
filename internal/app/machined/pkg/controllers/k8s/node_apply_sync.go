// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package k8s

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/siderolabs/go-retry/retry"
	"go.uber.org/zap"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	corev1client "k8s.io/client-go/kubernetes/typed/core/v1"

	"github.com/siderolabs/talos/pkg/machinery/constants"
	"github.com/siderolabs/talos/pkg/machinery/resources/k8s"
)

// nodeSpec is what the machine configuration asks for on the Node object.
type nodeSpec struct {
	labels      map[string]string
	annotations map[string]string
	taints      []k8s.NodeTaintSpecSpec
	cordoned    bool
}

// errTaintsRefused reports that the API server refused a change of the
// node's taints.
var errTaintsRefused = errors.New("the API server refused to change the node taints")

// syncRetryTimeout bounds the retries of one update on conflicts and on
// authorization errors while the node is still registering.
const syncRetryTimeout = 10 * time.Second

// syncNode brings the Node object in line with the spec in two updates.
//
// The first update sets labels, annotations and the cordon and leaves the
// taints as they are; the second one sets the taints. They are separate
// because the NodeRestriction admission plugin forbids a kubelet to change the
// taints of its own Node, and a worker updates its Node with the kubelet
// credential: when both went in one update, a taint change also blocked the
// labels (HeimdallOS/heimdall#69). A refused taint change is logged once as a
// warning instead of failing the controller, because retrying cannot succeed.
func (ctrl *NodeApplyController) syncNode(ctx context.Context, logger *zap.Logger, nodes corev1client.NodeInterface, name string, spec nodeSpec) error {
	err := retryUpdate(ctx, "labels, annotations and cordon of node "+name, true, func(ctx context.Context) error {
		return ctrl.updateMetadata(ctx, logger, nodes, name, spec)
	})
	if err != nil {
		return err
	}

	// the metadata update just passed with the same credential, so a refusal
	// now is about the taints and will not go away on retry
	err = retryUpdate(ctx, "taints of node "+name, false, func(ctx context.Context) error {
		return ctrl.updateTaints(ctx, logger, nodes, name, spec.taints)
	})

	switch {
	case errors.Is(err, errTaintsRefused):
		ctrl.reportRefusedTaints(logger, spec.taints, err)

		return nil
	case err != nil:
		return err
	default:
		ctrl.refusedTaints = ""

		return nil
	}
}

// retryUpdate runs update and retries conflicts, and authorization errors when retryForbidden
// is set: the node authorizer lets a kubelet update its Node only some time
// after the node registered.
func retryUpdate(ctx context.Context, what string, retryForbidden bool, update func(ctx context.Context) error) error {
	err := retry.Constant(syncRetryTimeout, retry.WithUnits(100*time.Millisecond)).RetryWithContext(ctx, func(ctx context.Context) error {
		err := update(ctx)
		if apierrors.IsConflict(err) || (retryForbidden && apierrors.IsForbidden(err)) {
			return retry.ExpectedError(err)
		}

		return err
	})
	if err != nil {
		return fmt.Errorf("updating %s: %w", what, err)
	}

	return nil
}

func (ctrl *NodeApplyController) updateMetadata(ctx context.Context, logger *zap.Logger, nodes corev1client.NodeInterface, name string, spec nodeSpec) error {
	node, err := nodes.Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("getting node: %w", err)
	}

	original := node.DeepCopy()

	if node.Labels == nil {
		node.Labels = map[string]string{}
	}

	if node.Annotations == nil {
		node.Annotations = map[string]string{}
	}

	if err := updateOwned(node, constants.AnnotationOwnedLabels, func(owned map[string]struct{}) {
		ctrl.ApplyLabels(logger, node, owned, spec.labels)
	}); err != nil {
		return err
	}

	if err := updateOwned(node, constants.AnnotationOwnedAnnotations, func(owned map[string]struct{}) {
		ctrl.ApplyAnnotations(logger, node, owned, spec.annotations)
	}); err != nil {
		return err
	}

	ctrl.ApplyCordoned(logger, node, spec.cordoned)

	return updateIfChanged(ctx, nodes, original, node)
}

func (ctrl *NodeApplyController) updateTaints(ctx context.Context, logger *zap.Logger, nodes corev1client.NodeInterface, name string, taints []k8s.NodeTaintSpecSpec) error {
	node, err := nodes.Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("getting node: %w", err)
	}

	original := node.DeepCopy()

	if node.Annotations == nil {
		node.Annotations = map[string]string{}
	}

	if err := updateOwned(node, constants.AnnotationOwnedTaints, func(owned map[string]struct{}) {
		ctrl.ApplyTaints(logger, node, owned, taints)
	}); err != nil {
		return err
	}

	err = updateIfChanged(ctx, nodes, original, node)
	if apierrors.IsForbidden(err) {
		return fmt.Errorf("%w: %w", errTaintsRefused, err)
	}

	return err
}

// updateOwned runs apply with the set of keys that HeimdallOS owns on the node,
// read from and written back to the given annotation.
func updateOwned(node *corev1.Node, annotation string, apply func(owned map[string]struct{})) error {
	owned, err := umarshalOwnedAnnotation(node, annotation)
	if err != nil {
		return fmt.Errorf("reading annotation %s: %w", annotation, err)
	}

	apply(owned)

	if err = marshalOwnedAnnotation(node, annotation, owned); err != nil {
		return fmt.Errorf("writing annotation %s: %w", annotation, err)
	}

	return nil
}

func updateIfChanged(ctx context.Context, nodes corev1client.NodeInterface, original, node *corev1.Node) error {
	if equality.Semantic.DeepEqual(original, node) {
		return nil
	}

	if _, err := nodes.Update(ctx, node, metav1.UpdateOptions{}); err != nil {
		return fmt.Errorf("updating node: %w", err)
	}

	return nil
}

func (ctrl *NodeApplyController) reportRefusedTaints(logger *zap.Logger, taints []k8s.NodeTaintSpecSpec, err error) {
	desired := describeTaints(taints)
	if desired == ctrl.refusedTaints {
		return
	}

	ctrl.refusedTaints = desired

	logger.Warn("node taints from the machine configuration were not applied: "+
		"the kubelet credential of a worker cannot change the taints of its own Node; "+
		"labels and annotations were applied, and the taints take effect when the node registers with Kubernetes again",
		zap.String("taints", desired), zap.Error(err))
}

func describeTaints(taints []k8s.NodeTaintSpecSpec) string {
	described := make([]string, 0, len(taints))

	for _, t := range taints {
		described = append(described, fmt.Sprintf("%s=%s:%s", t.Key, t.Value, t.Effect))
	}

	slices.Sort(described)

	if len(described) == 0 {
		return "(none)"
	}

	return strings.Join(described, ",")
}
