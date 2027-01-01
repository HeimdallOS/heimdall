// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.
package nodeapi

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap/zaptest"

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
