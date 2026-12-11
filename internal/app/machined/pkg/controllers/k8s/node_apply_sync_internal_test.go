// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package k8s

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"

	"github.com/siderolabs/talos/pkg/machinery/resources/k8s"
)

const nodeName = "worker-1"

func registeredNode() *corev1.Node {
	return &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{
			Name:        nodeName,
			Labels:      map[string]string{"kubernetes.io/hostname": nodeName},
			Annotations: map[string]string{},
		},
	}
}

// withNodeRestriction makes the fake API server refuse a taint change, as the
// NodeRestriction admission plugin does for a request with a kubelet credential.
func withNodeRestriction(client *fake.Clientset) *int {
	refused := 0

	client.PrependReactor("update", "nodes", func(action clienttesting.Action) (bool, runtime.Object, error) {
		updated := action.(clienttesting.UpdateAction).GetObject().(*corev1.Node) //nolint:forcetypeassert,errcheck // the reactor is registered for node updates

		stored, err := client.Tracker().Get(corev1.SchemeGroupVersion.WithResource("nodes"), "", updated.Name)
		if err != nil {
			return true, nil, err
		}

		if !equality.Semantic.DeepEqual(stored.(*corev1.Node).Spec.Taints, updated.Spec.Taints) { //nolint:forcetypeassert,errcheck // the tracker stores nodes
			refused++

			return true, nil, apierrors.NewForbidden(corev1.Resource("nodes"), updated.Name, assert.AnError)
		}

		return false, nil, nil
	})

	return &refused
}

func dedicatedSpec() nodeSpec {
	return nodeSpec{
		labels: map[string]string{"zone": "a", "storage": "ssd"},
		taints: []k8s.NodeTaintSpecSpec{{Key: "dedicated", Value: "storage", Effect: "NoSchedule"}},
	}
}

func TestSyncNodeAppliesLabelsWhenTheAPIServerRefusesTaints(t *testing.T) {
	t.Parallel()

	client := fake.NewClientset(registeredNode())
	refused := withNodeRestriction(client)

	core, logs := observer.New(zapcore.WarnLevel)
	ctrl := &NodeApplyController{}

	// reconcile twice, as the controller does on every node status update
	for range 2 {
		require.NoError(t, ctrl.syncNode(t.Context(), zap.New(core), client.CoreV1().Nodes(), nodeName, dedicatedSpec()))
	}

	node, err := client.CoreV1().Nodes().Get(t.Context(), nodeName, metav1.GetOptions{})
	require.NoError(t, err)

	assert.Equal(t, "a", node.Labels["zone"])
	assert.Equal(t, "ssd", node.Labels["storage"])
	assert.Empty(t, node.Spec.Taints)
	assert.Equal(t, 2, *refused, "each reconcile tries the taints once, without retrying a refusal")

	warnings := logs.FilterMessageSnippet("node taints from the machine configuration were not applied").All()
	require.Len(t, warnings, 1, "the refusal is reported once, not on every reconcile")
	assert.Equal(t, "dedicated=storage:NoSchedule", warnings[0].ContextMap()["taints"])
}

func TestSyncNodeReportsARefusalAgainWhenTheTaintsChange(t *testing.T) {
	t.Parallel()

	client := fake.NewClientset(registeredNode())
	withNodeRestriction(client)

	core, logs := observer.New(zapcore.WarnLevel)
	ctrl := &NodeApplyController{}

	spec := dedicatedSpec()
	require.NoError(t, ctrl.syncNode(t.Context(), zap.New(core), client.CoreV1().Nodes(), nodeName, spec))

	spec.taints[0].Effect = "NoExecute"
	require.NoError(t, ctrl.syncNode(t.Context(), zap.New(core), client.CoreV1().Nodes(), nodeName, spec))

	assert.Equal(t, 2, logs.FilterMessageSnippet("were not applied").Len())
}

func TestSyncNodeAppliesLabelsAndTaintsWithAnAdminCredential(t *testing.T) {
	t.Parallel()

	client := fake.NewClientset(registeredNode())

	core, logs := observer.New(zapcore.WarnLevel)
	ctrl := &NodeApplyController{}

	require.NoError(t, ctrl.syncNode(t.Context(), zap.New(core), client.CoreV1().Nodes(), nodeName, dedicatedSpec()))

	node, err := client.CoreV1().Nodes().Get(t.Context(), nodeName, metav1.GetOptions{})
	require.NoError(t, err)

	assert.Equal(t, "a", node.Labels["zone"])
	assert.Equal(t, []corev1.Taint{{Key: "dedicated", Value: "storage", Effect: corev1.TaintEffectNoSchedule}}, node.Spec.Taints)
	assert.Equal(t, `["dedicated"]`, node.Annotations["talos.dev/owned-taints"])
	assert.Zero(t, logs.Len())
}

func TestSyncNodeSkipsTheUpdateWhenNothingChanges(t *testing.T) {
	t.Parallel()

	client := fake.NewClientset(registeredNode())
	ctrl := &NodeApplyController{}

	require.NoError(t, ctrl.syncNode(t.Context(), zap.NewNop(), client.CoreV1().Nodes(), nodeName, dedicatedSpec()))

	client.ClearActions()

	require.NoError(t, ctrl.syncNode(t.Context(), zap.NewNop(), client.CoreV1().Nodes(), nodeName, dedicatedSpec()))

	for _, action := range client.Actions() {
		assert.NotEqual(t, "update", action.GetVerb(), "a node already in line with the spec is not written")
	}
}
