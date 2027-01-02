// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package nodeapi

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap/zaptest"

	commonapi "github.com/siderolabs/talos/pkg/machinery/api/common"
	"github.com/siderolabs/talos/pkg/machinery/config/machine"
)

func TestImagesListedByReader(t *testing.T) {
	t.Parallel()

	node := newNode(t, "worker-1", machine.TypeWorker)
	s := NewServer(node, zaptest.NewLogger(t))

	w := serve(t, s, nodeRequest(http.MethodGet, "/apis/"+GroupVersion+"/images", "os:reader", ""))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	body := decode(t, w)
	items := body["items"].([]any)
	assert.NotEmpty(t, items)
}

func TestImagesGetByName(t *testing.T) {
	t.Parallel()

	node := newNode(t, "worker-1", machine.TypeWorker)
	s := NewServer(node, zaptest.NewLogger(t))

	// list to find the object name
	w := serve(t, s, nodeRequest(http.MethodGet, "/apis/"+GroupVersion+"/images", "os:reader", ""))
	require.Equal(t, http.StatusOK, w.Code)
	items := decode(t, w)["items"].([]any)
	require.NotEmpty(t, items)
	name := items[0].(map[string]any)["metadata"].(map[string]any)["name"].(string)

	// get by name
	w2 := serve(t, s, nodeRequest(http.MethodGet, "/apis/"+GroupVersion+"/images/"+name, "os:reader", ""))
	require.Equal(t, http.StatusOK, w2.Code, w2.Body.String())
	assert.Equal(t, name, decode(t, w2)["metadata"].(map[string]any)["name"])
}

// TestImageListCallsAllThreeSources checks that listImages calls ImageList for all three
// namespace/driver pairs: cri, system, and inmem.
func TestImageListCallsAllThreeSources(t *testing.T) {
	t.Parallel()
	node := newNode(t, "worker-1", machine.TypeWorker)
	s := NewServer(node, zaptest.NewLogger(t))
	w := serve(t, s, nodeRequest(http.MethodGet, "/apis/"+GroupVersion+"/images", "os:reader", ""))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	node.mu.Lock()
	calls := node.imageListCalls
	node.mu.Unlock()

	require.Len(t, calls, 3, "expected exactly 3 ImageList calls (cri, system, inmem)")

	type pair struct{ driver, ns int32 }

	got := make([]pair, len(calls))
	for i, c := range calls {
		got[i] = pair{int32(c.Driver), int32(c.Namespace)}
	}

	assert.Contains(t, got, pair{int32(commonapi.ContainerDriver_CRI), int32(commonapi.ContainerdNamespace_NS_CRI)},
		"missing cri pair")
	assert.Contains(t, got, pair{int32(commonapi.ContainerDriver_CRI), int32(commonapi.ContainerdNamespace_NS_SYSTEM)},
		"missing system pair")
	assert.Contains(t, got, pair{int32(commonapi.ContainerDriver_CONTAINERD), int32(commonapi.ContainerdNamespace_NS_SYSTEM)},
		"missing inmem pair")
}

// TestImagesGetByNameHasTypeMeta checks that a single image fetched by name includes
// apiVersion and kind (required for kubectl get images <name> -o yaml).
func TestImagesGetByNameHasTypeMeta(t *testing.T) {
	t.Parallel()
	node := newNode(t, "worker-1", machine.TypeWorker)
	s := NewServer(node, zaptest.NewLogger(t))
	// list to find the object name
	w := serve(t, s, nodeRequest(http.MethodGet, "/apis/"+GroupVersion+"/images", "os:reader", ""))
	require.Equal(t, http.StatusOK, w.Code)
	items := decode(t, w)["items"].([]any)
	require.NotEmpty(t, items)
	name := items[0].(map[string]any)["metadata"].(map[string]any)["name"].(string)
	// get by name
	w2 := serve(t, s, nodeRequest(http.MethodGet, "/apis/"+GroupVersion+"/images/"+name, "os:reader", ""))
	require.Equal(t, http.StatusOK, w2.Code, w2.Body.String())
	body := decode(t, w2)
	assert.Equal(t, GroupVersion, body["apiVersion"], "apiVersion must be set")
	assert.Equal(t, "Image", body["kind"], "kind must be set")
}
