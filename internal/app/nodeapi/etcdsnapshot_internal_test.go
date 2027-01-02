// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package nodeapi

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap/zaptest"
	"k8s.io/client-go/kubernetes"

	"github.com/siderolabs/talos/pkg/machinery/config/machine"
)

func TestEtcdSnapshotStreamsOctetStream(t *testing.T) {
	t.Parallel()

	node := newNode(t, "cp-1", machine.TypeControlPlane)
	node.makeControlPlane(t, "cp-1")
	s := NewServer(node, zaptest.NewLogger(t))

	// GET /apis/.../etcdsnapshots/cp-1.etcdsnapshot/snapshot
	path := "/apis/" + GroupVersion + "/etcdsnapshots/cp-1.etcdsnapshot/snapshot"
	w := serve(t, s, nodeRequest(http.MethodGet, path, "os:admin", ""))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, "application/octet-stream", w.Header().Get("Content-Type"))
	assert.Equal(t, "fake-etcd-snapshot-data", w.Body.String())
}

func TestEtcdSnapshotRequiresAdminRole(t *testing.T) {
	t.Parallel()

	node := newNode(t, "cp-1", machine.TypeControlPlane)
	node.makeControlPlane(t, "cp-1")
	s := NewServer(node, zaptest.NewLogger(t))

	path := "/apis/" + GroupVersion + "/etcdsnapshots/cp-1.etcdsnapshot/snapshot"

	// A reader must be denied.
	w := serve(t, s, nodeRequest(http.MethodGet, path, "os:reader", ""))
	assert.Equal(t, http.StatusForbidden, w.Code)

	// An operator must also be denied: an operator could read all Secrets via
	// an etcd snapshot, so snapshot access is restricted to admins.
	w = serve(t, s, nodeRequest(http.MethodGet, path, "os:operator", ""))
	assert.Equal(t, http.StatusForbidden, w.Code)
}

// TestEtcdSnapshotAggregatedRoles verifies that through the kube-apiserver path
// a reader and an operator are denied and an admin receives the snapshot.
func TestEtcdSnapshotAggregatedRoles(t *testing.T) {
	t.Parallel()

	node := newNode(t, "cp-1", machine.TypeControlPlane)
	node.makeControlPlane(t, "cp-1")
	s := NewServer(node, zaptest.NewLogger(t))

	cluster := fakeCluster("cp-1")
	s.kubeClient = func(context.Context) (kubernetes.Interface, error) { return cluster, nil }

	path := "/apis/" + GroupVersion + "/etcdsnapshots/cp-1/snapshot"

	w := serve(t, s, aggregatedRequest(http.MethodGet, path, "reader", ""))
	require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())

	// An operator could read all Secrets via an etcd snapshot, so snapshot
	// access is restricted to admins.
	w = serve(t, s, aggregatedRequest(http.MethodGet, path, "operator", ""))
	require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())

	w = serve(t, s, aggregatedRequest(http.MethodGet, path, "admin", ""))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, "application/octet-stream", w.Header().Get("Content-Type"))
	assert.Contains(t, w.Body.String(), "fake-etcd-snapshot")
}

func TestEtcdSnapshotThatBreaksOffIsNotAWholeFile(t *testing.T) {
	t.Parallel()

	node := newNode(t, "cp-1", machine.TypeControlPlane)
	node.makeControlPlane(t, "cp-1")
	node.snapshotErr = errors.New("etcd went away")
	s := NewServer(node, zaptest.NewLogger(t))

	path := "/apis/" + GroupVersion + "/etcdsnapshots/cp-1.etcdsnapshot/snapshot"

	assert.PanicsWithValue(t, http.ErrAbortHandler, func() {
		serve(t, s, nodeRequest(http.MethodGet, path, "os:admin", ""))
	})
}

// stuckWriter fails every write, like a client which has gone away.
type stuckWriter struct{ *httptest.ResponseRecorder }

func (stuckWriter) Write([]byte) (int, error) { return 0, errors.New("client is gone") }

func TestEtcdSnapshotStopsWhenTheClientIsGone(t *testing.T) {
	t.Parallel()

	node := newNode(t, "cp-1", machine.TypeControlPlane)
	node.makeControlPlane(t, "cp-1")
	node.snapshotDone = make(chan struct{})
	s := NewServer(node, zaptest.NewLogger(t))

	path := "/apis/" + GroupVersion + "/etcdsnapshots/cp-1.etcdsnapshot/snapshot"

	assert.PanicsWithValue(t, http.ErrAbortHandler, func() {
		s.ServeHTTP(stuckWriter{httptest.NewRecorder()}, nodeRequest(http.MethodGet, path, "os:admin", ""))
	})

	select {
	case <-node.snapshotDone:
	case <-time.After(5 * time.Second):
		t.Fatal("the snapshot still waits for a reader")
	}
}

// TestEtcdSnapshotClusterRoles: nodeapi asks Kubernetes for create on the snapshot, so a role that
// doesn't grant it gets a 403 through kube-apiserver.
func TestEtcdSnapshotClusterRoles(t *testing.T) {
	t.Parallel()

	got := map[string]bool{}
	for _, role := range []string{ClusterRoleReader, ClusterRoleOperator, ClusterRoleAdmin} {
		got[role] = slices.Contains(createdBy(t, role), resourceEtcdSnapshots+"/"+subresourceSnapshot)
	}

	assert.Equal(t, map[string]bool{
		ClusterRoleReader:   false,
		ClusterRoleOperator: false,
		ClusterRoleAdmin:    true,
	}, got)
}
