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
		"/apis/"+GroupVersion+"/kernellogs/cp-1.kernellogs/log", "os:operator", ""))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "Booting")
}

func TestKernelLogDeniesReader(t *testing.T) {
	t.Parallel()

	node := newNode(t, "cp-1", machine.TypeControlPlane)
	node.makeControlPlane(t, "cp-1")
	s := NewServer(node, zaptest.NewLogger(t))

	w := serve(t, s, nodeRequest(http.MethodGet,
		"/apis/"+GroupVersion+"/kernellogs/cp-1.kernellogs/log", "os:reader", ""))
	assert.Equal(t, http.StatusForbidden, w.Code)
}

func TestPacketCaptureDeniesReader(t *testing.T) {
	t.Parallel()

	node := newNode(t, "worker-1", machine.TypeWorker)
	s := NewServer(node, zaptest.NewLogger(t))

	w := serve(t, s, nodeRequest(http.MethodGet,
		"/apis/"+GroupVersion+"/packetcaptures/worker-1.packetcaptures/proxy?interface=eth0", "os:reader", ""))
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
		{"/apis/" + GroupVersion + "/kernellogs/cp-1.kernellogs/log", "kernellog"},
		{"/apis/" + GroupVersion + "/packetcaptures/cp-1.packetcaptures/proxy?interface=eth0", "packetcapture"},
	}

	for _, tc := range cases {
		t.Run(tc.name+"/admin", func(t *testing.T) {
			t.Parallel()

			w := serve(t, s, aggregatedRequest(http.MethodGet, tc.path, "admin", ""))
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		})
		t.Run(tc.name+"/reader", func(t *testing.T) {
			t.Parallel()

			w := serve(t, s, aggregatedRequest(http.MethodGet, tc.path, "reader", ""))
			require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
		})
	}
}

func TestPacketCaptureRefusesBadParameters(t *testing.T) {
	t.Parallel()

	node := newNode(t, "worker-1", machine.TypeWorker)
	s := NewServer(node, zaptest.NewLogger(t))

	for query, want := range map[string]string{
		"":                                    "name the network interface",
		"?interface=eth0&snapLen=many":        "snapLen must be a positive number",
		"?interface=eth0&snapLen=0":           "snapLen must be a positive number",
		"?interface=eth0&maxDuration=forever": "maxDuration must be a positive duration",
		"?interface=eth0&maxDuration=-5s":     "maxDuration must be a positive duration",
		"?interface=eth0&maxSize=big":         "maxSize must be a positive number of bytes",
		"?interface=eth0&maxSize=0":           "maxSize must be a positive number of bytes",
		"?interface=eth0&maxDuration=10m1s":   "maxDuration must be at most",
		"?interface=eth0&maxSize=104857601":   "maxSize must be at most",
	} {
		w := serve(t, s, nodeRequest(http.MethodGet, "/apis/"+GroupVersion+"/packetcaptures/worker-1/proxy"+query, "os:operator", ""))
		require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())

		body := decode(t, w)
		assert.Equal(t, "Status", body["kind"])
		assert.Contains(t, body["message"], want)
	}
}

// TestPacketCaptureRejectsConcurrentExcess verifies that the server enforces the per-node
// concurrent capture limit and returns 429 when all slots are taken.
func TestPacketCaptureRejectsConcurrentExcess(t *testing.T) {
	t.Parallel()

	node := newNode(t, "worker-1", machine.TypeWorker)
	s := NewServer(node, zaptest.NewLogger(t))

	// Fill all capture slots without releasing them.
	for range maxConcurrentCaptures {
		s.captureSlots <- struct{}{}
	}

	w := serve(t, s, nodeRequest(http.MethodGet,
		"/apis/"+GroupVersion+"/packetcaptures/worker-1/proxy?interface=eth0", "os:operator", ""))
	require.Equal(t, http.StatusTooManyRequests, w.Code, w.Body.String())

	body := decode(t, w)
	assert.Equal(t, "Status", body["kind"])
	assert.Contains(t, body["message"], "too many concurrent packet captures")
}

// TestPacketCaptureStopsAtTheSizeLimit checks that no more than maxSize bytes reach the client.
func TestPacketCaptureStopsAtTheSizeLimit(t *testing.T) {
	t.Parallel()

	s := NewServer(newNode(t, "worker-1", machine.TypeWorker), zaptest.NewLogger(t))

	w := serve(t, s, nodeRequest(http.MethodGet,
		"/apis/"+GroupVersion+"/packetcaptures/worker-1/proxy?interface=eth0&maxSize=2", "os:operator", ""))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, 2, w.Body.Len())
}

func TestDiscoveryListsTheStreams(t *testing.T) {
	t.Parallel()

	s := NewServer(newNode(t, "worker-1", machine.TypeWorker), zaptest.NewLogger(t))

	w := serve(t, s, nodeRequest(http.MethodGet, "/apis/"+GroupVersion, "os:reader", ""))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	for _, name := range []string{"kernellogs/log", "packetcaptures/proxy", "nodeservices/log"} {
		assert.Contains(t, w.Body.String(), `"`+name+`"`)
	}
}
