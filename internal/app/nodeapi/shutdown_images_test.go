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

func sdBody(spec string) string {
	return `{"apiVersion":"node.heimdallos.dev/v1alpha1","kind":"Shutdown","metadata":{},"spec":{` + spec + `}}`
}

func TestShutdownAccepted(t *testing.T) {
	t.Parallel()

	node := newNode(t, "worker-1", machine.TypeWorker)
	s := NewServer(node, zaptest.NewLogger(t))

	w := serve(t, s, nodeRequest(http.MethodPost, "/apis/"+GroupVersion+"/shutdowns",
		"os:admin", sdBody(`"nodeName":"worker-1"`)))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	body := decode(t, w)
	assert.Equal(t, "Accepted", body["status"].(map[string]any)["phase"])
}

func TestShutdownDryRun(t *testing.T) {
	t.Parallel()

	node := newNode(t, "worker-1", machine.TypeWorker)
	s := NewServer(node, zaptest.NewLogger(t))

	w := serve(t, s, nodeRequest(http.MethodPost, "/apis/"+GroupVersion+"/shutdowns?dryRun=All",
		"os:admin", sdBody(`"nodeName":"worker-1"`)))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	assert.Equal(t, "DryRun", decode(t, w)["status"].(map[string]any)["phase"])
}

func TestShutdownRequiresAdmin(t *testing.T) {
	t.Parallel()

	node := newNode(t, "worker-1", machine.TypeWorker)
	s := NewServer(node, zaptest.NewLogger(t))

	w := serve(t, s, nodeRequest(http.MethodPost, "/apis/"+GroupVersion+"/shutdowns",
		"os:operator", sdBody(`"nodeName":"worker-1"`)))
	assert.Equal(t, http.StatusForbidden, w.Code)
}

func TestImagesListed(t *testing.T) {
	t.Parallel()

	node := newNode(t, "worker-1", machine.TypeWorker)
	s := NewServer(node, zaptest.NewLogger(t))

	w := serve(t, s, nodeRequest(http.MethodGet, "/apis/"+GroupVersion+"/images",
		"os:reader", ""))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	body := decode(t, w)
	items := body["items"].([]any)
	assert.NotEmpty(t, items)
}
