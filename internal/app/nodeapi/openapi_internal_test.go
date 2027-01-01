// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package nodeapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap/zaptest"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/openapi3"
	"k8s.io/client-go/rest"

	"github.com/siderolabs/talos/pkg/machinery/config/machine"
)

// discoveryClient returns the client with which kubectl reads the OpenAPI documents, connected
// to a worker node as a reader.
func discoveryClient(t *testing.T) *discovery.DiscoveryClient {
	t.Helper()

	s := NewServer(newNode(t, "worker-1", machine.TypeWorker), zaptest.NewLogger(t))

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.TLS = nodeRequest(r.Method, "/", "os:reader", "").TLS
		s.ServeHTTP(w, r)
	}))
	t.Cleanup(ts.Close)

	client, err := discovery.NewDiscoveryClientForConfig(&rest.Config{Host: ts.URL})
	require.NoError(t, err)

	return client
}

func TestOpenAPIForKubectl(t *testing.T) {
	t.Parallel()

	client := discoveryClient(t)
	resources := openapi3.NewRootAndResources(client.OpenAPIV3())

	for _, kind := range []string{"Reboot", "Reset", "Upgrade"} {
		gvk := schema.GroupVersionKind{Group: Group, Version: Version, Kind: kind}

		supported, err := resources.SupportsQueryParam(gvk, http.MethodPost, "fieldValidation")
		require.NoError(t, err)
		assert.True(t, supported, kind)

		// kubectl asks for PATCH. This error tells it to check the object itself and to go on; with
		// any other error it stops.
		_, err = resources.SupportsQueryParam(gvk, http.MethodPatch, "fieldValidation")

		var notFound *openapi3.OperationNotFoundError

		require.ErrorAs(t, err, &notFound)
	}

	// kubectl up to 1.37 needs this document to check the object
	doc, err := client.OpenAPISchema()
	require.NoError(t, err)
	assert.Equal(t, "2.0", doc.GetSwagger())
	assert.Empty(t, doc.GetDefinitions().GetAdditionalProperties())
}

// The document has all requests for the kinds, and no request which nodeapi refuses.
func TestOpenAPIDescribesTheRequests(t *testing.T) {
	t.Parallel()

	node := newNode(t, "worker-1", machine.TypeWorker)

	all, err := kinds(t.Context(), node.st)
	require.NoError(t, err)

	described := map[string][]string{}

	for path, operations := range openAPIV3(all)["paths"].(object) {
		for method := range operations.(object) {
			rest := strings.TrimPrefix(path, "/apis/"+GroupVersion+"/")

			req, err := parseRequest(all, strings.ToUpper(method), strings.ReplaceAll(rest, "{name}", "worker-1.x"), nil)
			require.NoError(t, err, "%s %s", method, path)

			described[req.kind.Plural] = append(described[req.kind.Plural], req.verb)
		}
	}

	for _, k := range all {
		assert.ElementsMatch(t, k.Verbs, described[k.Plural], k.Plural)
	}
}

func TestOpenAPIPaths(t *testing.T) {
	t.Parallel()

	s := NewServer(newNode(t, "worker-1", machine.TypeWorker), zaptest.NewLogger(t))

	index := func() string {
		w := serve(t, s, nodeRequest(http.MethodGet, pathOpenAPIV3, "os:reader", ""))
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())

		group := decode(t, w)["paths"].(map[string]any)["apis/"+GroupVersion].(map[string]any)

		return group["serverRelativeURL"].(string)
	}

	// the hash only changes with the document, or clients would read it again every time
	url := index()
	assert.Equal(t, url, index())

	// kube-apiserver reads the documents as well, and must not find the group in them
	w := serve(t, s, aggregatedRequest(http.MethodGet, pathOpenAPIV3, "system:aggregator", ""))
	require.Equal(t, http.StatusOK, w.Code)
	assert.JSONEq(t, `{"paths":{}}`, w.Body.String())

	for _, path := range []string{pathOpenAPIV3, url, pathOpenAPIV2} {
		w := serve(t, s, aggregatedRequest(http.MethodGet, path, "system:aggregator", ""))
		require.Equal(t, http.StatusOK, w.Code, path)
		assert.Equal(t, "application/json", w.Header().Get("Content-Type"), path)
		assert.NotEmpty(t, decode(t, w), path)
	}

	r := nodeRequest(http.MethodGet, pathOpenAPIV2, "os:reader", "")
	r.Header.Set("Accept", acceptOpenAPIV2)
	assert.Equal(t, contentTypeOpenAPIV2, serve(t, s, r).Header().Get("Content-Type"))

	w = serve(t, s, nodeRequest(http.MethodGet, pathOpenAPIV3+"/apis/apps/v1", "os:reader", ""))
	assert.Equal(t, http.StatusNotFound, w.Code)
}
