// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package nodeapi

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap/zaptest"
	"k8s.io/apimachinery/pkg/util/sets"
	apirequest "k8s.io/apiserver/pkg/endpoints/request"
	"k8s.io/apiserver/pkg/server/filters"

	"github.com/siderolabs/talos/pkg/machinery/config/machine"
)

// TestStreamsAreLongRunning puts the paths of the streams through the check kube-apiserver decides
// with whether a request ends after 60 seconds, or after the time in the parameter "timeout".
func TestStreamsAreLongRunning(t *testing.T) {
	t.Parallel()

	// the arguments are those of kube-apiserver, in pkg/controlplane/apiserver/config.go
	longRunning := filters.BasicLongRunningRequestCheck(
		sets.NewString("watch", "proxy"),
		sets.NewString("attach", "exec", "proxy", "log", "portforward"),
	)
	parser := &apirequest.RequestInfoFactory{
		APIPrefixes:          sets.NewString("api", "apis"),
		GrouplessAPIPrefixes: sets.NewString("api"),
	}

	// a support bundle is collected in less than 60 seconds
	limited := []string{resourceSupportBundles + "/" + subresourceArchive}

	var checked []string

	for _, k := range handwrittenKinds() {
		for _, sub := range k.subresources() {
			paths := []string{""}
			if sub == subresourceProxy && len(k.ProxyPaths) > 0 {
				paths = k.ProxyPaths
			}

			for _, path := range paths {
				req := &request{kind: k, name: "node-1", subresource: sub, proxyPath: path}
				r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, req.path()+"?timeout=1s", nil)

				info, err := parser.NewRequestInfo(r)
				require.NoError(t, err)

				name := k.Plural + "/" + sub
				assert.Equal(t, !slices.Contains(limited, name), longRunning(r, info), req.path())

				checked = append(checked, strings.TrimSuffix(name+"/"+path, "/"))
			}
		}
	}

	assert.ElementsMatch(t, []string{
		"diagnostics/proxy/ping",
		"diagnostics/proxy/resolve",
		"diagnostics/proxy/traceroute",
		"etcdsnapshots/proxy",
		"kernellogs/log",
		"nodeservices/log",
		"packetcaptures/proxy",
		"supportbundles/archive",
	}, checked)
}

func TestUnknownProxyPathsAreNotFound(t *testing.T) {
	t.Parallel()

	node := newNode(t, "cp-1", machine.TypeControlPlane)
	node.makeControlPlane(t, "cp-1")
	node.diagnosticsClient = &fakeDiagnostics{}
	s := NewServer(node, zaptest.NewLogger(t))

	for _, path := range []string{
		"diagnostics/cp-1/proxy",
		"diagnostics/cp-1/proxy/reboot",
		"diagnostics/cp-1/proxy/ping/more",
		"diagnostics/cp-1/ping",
		"etcdsnapshots/cp-1/proxy/ping",
		"etcdsnapshots/cp-1/snapshot",
		"kernellogs/cp-1/log/ping",
		"nodeservices/cp-1.etcd/log/ping",
		"packetcaptures/cp-1/proxy/ping",
	} {
		w := serve(t, s, nodeRequest(http.MethodGet, "/apis/"+GroupVersion+"/"+path+"?target=192.0.2.1", "os:admin", ""))
		assert.Equal(t, http.StatusNotFound, w.Code, path)
	}
}

func TestForwardedAnswersKeepTheirHeaders(t *testing.T) {
	t.Parallel()

	from := httptest.NewRecorder()
	from.Header().Set("Content-Type", "application/vnd.tcpdump.pcap")
	from.Header().Set("Content-Disposition", `attachment; filename="capture.pcap"`)
	from.Header().Set("X-Content-Type-Options", "nosniff")
	from.Header().Set("X-Internal", "stays on the node")
	from.WriteHeader(http.StatusOK)
	from.WriteString("packets") //nolint:errcheck // a recorder doesn't fail

	resp := from.Result()
	defer resp.Body.Close() //nolint:errcheck

	to := httptest.NewRecorder()
	copyResponse(to, resp)

	got := to.Result()
	defer got.Body.Close() //nolint:errcheck

	assert.Equal(t, "application/vnd.tcpdump.pcap", got.Header.Get("Content-Type"))
	assert.Equal(t, `attachment; filename="capture.pcap"`, got.Header.Get("Content-Disposition"))
	assert.Equal(t, "nosniff", got.Header.Get("X-Content-Type-Options"))
	assert.Empty(t, got.Header.Get("X-Internal"))
	assert.Equal(t, "packets", to.Body.String())
}

func TestErrorsOfADirectRequestNameTheNode(t *testing.T) {
	t.Parallel()

	s := NewServer(newNode(t, "worker-1", machine.TypeWorker), zaptest.NewLogger(t))

	target, err := s.resolve(t.Context(), &caller{}, &request{})
	require.NoError(t, err)
	assert.Equal(t, "worker-1", target.Name)
	assert.True(t, target.Local)
}
