// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.
package nodeapi

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap/zaptest"
	coordinationv1 "k8s.io/api/coordination/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/siderolabs/talos/pkg/machinery/config/machine"
)

// cpUpgradeInProgress returns a fake Kubernetes client that already has a CP upgrade
// fence lease held by holderNode.
func cpUpgradeInProgress(holderNode string) kubernetes.Interface {
	now := metav1.NewMicroTime(time.Now())
	ttl := int32(int(upgradeFenceTTL.Seconds()))
	return fake.NewClientset(&coordinationv1.Lease{
		ObjectMeta: metav1.ObjectMeta{
			Name:      upgradeFenceLease,
			Namespace: upgradeFenceNamespace,
		},
		Spec: coordinationv1.LeaseSpec{
			HolderIdentity:       &holderNode,
			AcquireTime:          &now,
			RenewTime:            &now,
			LeaseDurationSeconds: &ttl,
		},
	})
}

func kubeClientFor(kube kubernetes.Interface) func(context.Context) (kubernetes.Interface, error) {
	return func(_ context.Context) (kubernetes.Interface, error) { return kube, nil }
}

func TestUpgradeFence_RefusesConcurrentCPUpgrade(t *testing.T) {
	t.Parallel()

	// cp-1 already holds the fence lease; cp-2 tries to upgrade at the same time.
	kube := cpUpgradeInProgress("cp-1")
	node := newNode(t, "cp-2", machine.TypeControlPlane)
	node.makeControlPlane(t, "cp-2")
	s := NewServer(node, zaptest.NewLogger(t))
	s.local.kubeClient = kubeClientFor(kube)

	w := serve(t, s, nodeRequest(http.MethodPost, upgradePath, "os:admin",
		upgradeBody(`"nodeName":"cp-2","image":"`+upgradeImage+`"`)))
	assert.Equal(t, http.StatusUnprocessableEntity, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "cp-1")
}

func TestUpgradeFence_AllowsWorkerUpgradeDuringCPUpgrade(t *testing.T) {
	t.Parallel()

	// CP upgrade in progress, but worker-1 is not a CP so the fence does not apply.
	kube := cpUpgradeInProgress("cp-1")
	node := newNode(t, "worker-1", machine.TypeWorker)
	s := NewServer(node, zaptest.NewLogger(t))
	s.local.kubeClient = kubeClientFor(kube)

	w := serve(t, s, nodeRequest(http.MethodPost, upgradePath, "os:admin",
		upgradeBody(`"nodeName":"worker-1","image":"`+upgradeImage+`"`)))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
}

func TestUpgradeFence_AllowsAllowQuorumLoss(t *testing.T) {
	t.Parallel()

	// cp-1 holds the fence, but cp-2 uses AllowQuorumLoss to override.
	kube := cpUpgradeInProgress("cp-1")
	node := newNode(t, "cp-2", machine.TypeControlPlane)
	node.makeControlPlane(t, "cp-2")
	s := NewServer(node, zaptest.NewLogger(t))
	s.local.kubeClient = kubeClientFor(kube)

	w := serve(t, s, nodeRequest(http.MethodPost, upgradePath, "os:admin",
		upgradeBody(`"nodeName":"cp-2","image":"`+upgradeImage+`","allowQuorumLoss":true`)))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
}
