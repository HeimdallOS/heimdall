// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.
package nodeapi

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap/zaptest"
	"k8s.io/client-go/kubernetes"

	"github.com/siderolabs/talos/pkg/machinery/config/machine"
)

func TestKernelLogStreamsToOperator(t *testing.T) {
	t.Parallel()
	node := newNode(t, "cp-1", machine.TypeControlPlane)
	node.makeControlPlane(t, "cp-1")
	s := NewServer(node, zaptest.NewLogger(t))

	w := serve(t, s, nodeRequest(http.MethodGet,
		"/apis/"+GroupVersion+"/kernellogs/cp-1.kernellogs/stream", "os:operator", ""))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "Booting")
}

func TestKernelLogDeniesReader(t *testing.T) {
	t.Parallel()
	node := newNode(t, "cp-1", machine.TypeControlPlane)
	node.makeControlPlane(t, "cp-1")
	s := NewServer(node, zaptest.NewLogger(t))

	w := serve(t, s, nodeRequest(http.MethodGet,
		"/apis/"+GroupVersion+"/kernellogs/cp-1.kernellogs/stream", "os:reader", ""))
	assert.Equal(t, http.StatusForbidden, w.Code)
}

func TestNodeFileListStreamsToAdmin(t *testing.T) {
	t.Parallel()
	node := newNode(t, "worker-1", machine.TypeWorker)
	s := NewServer(node, zaptest.NewLogger(t))

	w := serve(t, s, nodeRequest(http.MethodGet,
		"/apis/"+GroupVersion+"/nodefiles/worker-1.nodefiles/list?root=/etc", "os:admin", ""))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
}

func TestNodeFileDeniesOperator(t *testing.T) {
	t.Parallel()
	node := newNode(t, "worker-1", machine.TypeWorker)
	s := NewServer(node, zaptest.NewLogger(t))

	w := serve(t, s, nodeRequest(http.MethodGet,
		"/apis/"+GroupVersion+"/nodefiles/worker-1.nodefiles/list?root=/etc", "os:operator", ""))
	assert.Equal(t, http.StatusForbidden, w.Code)
}

func TestPacketCaptureDeniesReader(t *testing.T) {
	t.Parallel()
	node := newNode(t, "worker-1", machine.TypeWorker)
	s := NewServer(node, zaptest.NewLogger(t))

	w := serve(t, s, nodeRequest(http.MethodGet,
		"/apis/"+GroupVersion+"/packetcaptures/worker-1.packetcaptures/capture?interface=eth0", "os:reader", ""))
	assert.Equal(t, http.StatusForbidden, w.Code)
}

// TestStreamingSubresourcesAggregatedRoles verifies that through the kube-apiserver path
// a reader is denied on streaming subresources (verbForSAR must use verbCreate).
func TestStreamingSubresourcesAggregatedRoles(t *testing.T) {
	t.Parallel()
	node := newNode(t, "cp-1", machine.TypeControlPlane)
	node.makeControlPlane(t, "cp-1")
	s := NewServer(node, zaptest.NewLogger(t))
	cluster := fakeCluster("cp-1")
	s.kubeClient = func(context.Context) (kubernetes.Interface, error) { return cluster, nil }

	cases := []struct {
		path string
		name string
	}{
		{"/apis/" + GroupVersion + "/kernellogs/cp-1.kernellogs/stream", "kernellog"},
		{"/apis/" + GroupVersion + "/packetcaptures/cp-1.packetcaptures/capture?interface=eth0", "packetcapture"},
		{"/apis/" + GroupVersion + "/nodefiles/cp-1.nodefiles/list?root=/etc", "nodefiles/list"},
		{"/apis/" + GroupVersion + "/nodefiles/cp-1.nodefiles/read?path=/etc/hosts", "nodefiles/read"},
	}

	for _, tc := range cases {
		t.Run(tc.name+"/reader→403", func(t *testing.T) {
			w := serve(t, s, aggregatedRequest(http.MethodGet, tc.path, "reader", ""))
			require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
		})
	}
}
