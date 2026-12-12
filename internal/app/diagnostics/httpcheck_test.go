// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package diagnostics //nolint:testpackage // sets the root certificates of the service

import (
	"crypto/x509"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/siderolabs/talos/pkg/machinery/api/heimdall/diagnostics"
)

// checkSteps splits what HTTPCheck sent into the steps and the result.
func checkSteps(t *testing.T, sent []*diagnostics.HTTPCheckResponse) ([]*diagnostics.HTTPCheckStep, *diagnostics.HTTPCheckResult) {
	t.Helper()

	require.NotEmpty(t, sent)

	steps := make([]*diagnostics.HTTPCheckStep, 0, len(sent)-1)

	for _, resp := range sent[:len(sent)-1] {
		require.NotNil(t, resp.GetStep())
		steps = append(steps, resp.GetStep())
	}

	result := sent[len(sent)-1].GetResult()
	require.NotNil(t, result)

	return steps, result
}

func phases(steps []*diagnostics.HTTPCheckStep) []diagnostics.HTTPCheckPhase {
	out := make([]diagnostics.HTTPCheckPhase, 0, len(steps))

	for _, step := range steps {
		out = append(out, step.GetPhase())
	}

	return out
}

func newTLSServer(t *testing.T) (*httptest.Server, *x509.CertPool) {
	t.Helper()

	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/old" {
			http.Redirect(w, r, "/new", http.StatusMovedPermanently)

			return
		}

		w.Write([]byte(strings.Repeat("x", 1000))) //nolint:errcheck
	}))
	t.Cleanup(server.Close)

	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())

	return server, roots
}

func TestHTTPCheckHTTPS(t *testing.T) {
	t.Parallel()

	server, roots := newTLSServer(t)

	s := NewService(nil)
	s.roots = roots

	stream := newFakeStream[diagnostics.HTTPCheckResponse](t)

	// The test certificate is issued for example.com and 127.0.0.1.
	require.NoError(t, s.HTTPCheck(&diagnostics.HTTPCheckRequest{Url: server.URL + "/"}, stream))

	steps, result := checkSteps(t, stream.sent)

	assert.Equal(t, []diagnostics.HTTPCheckPhase{
		diagnostics.HTTPCheckPhase_HTTP_CHECK_PHASE_CONNECT,
		diagnostics.HTTPCheckPhase_HTTP_CHECK_PHASE_TLS,
		diagnostics.HTTPCheckPhase_HTTP_CHECK_PHASE_FIRST_BYTE,
		diagnostics.HTTPCheckPhase_HTTP_CHECK_PHASE_BODY,
	}, phases(steps))

	tls := steps[1].GetTls()
	assert.True(t, tls.GetVerified(), tls.GetVerifyError())
	assert.Equal(t, "http/1.1", tls.GetAlpn())
	require.NotEmpty(t, tls.GetCertificates())
	assert.Contains(t, tls.GetCertificates()[0].GetIpAddresses(), "127.0.0.1")

	assert.True(t, result.GetSuccess(), result.GetError())
	assert.EqualValues(t, http.StatusOK, result.GetStatusCode())
	assert.Equal(t, "HTTP/1.1", result.GetProtocol())
	assert.EqualValues(t, 1000, result.GetBodyBytes())
	assert.Equal(t, strings.TrimPrefix(server.URL, "https://"), result.GetRemoteAddress())
}

func TestHTTPCheckRedirectIsNotFollowed(t *testing.T) {
	t.Parallel()

	server, roots := newTLSServer(t)

	s := NewService(nil)
	s.roots = roots

	stream := newFakeStream[diagnostics.HTTPCheckResponse](t)

	require.NoError(t, s.HTTPCheck(&diagnostics.HTTPCheckRequest{Url: server.URL + "/old"}, stream))

	_, result := checkSteps(t, stream.sent)
	assert.True(t, result.GetSuccess())
	assert.EqualValues(t, http.StatusMovedPermanently, result.GetStatusCode())
	assert.Equal(t, "/new", result.GetLocation())
}

func TestHTTPCheckUntrustedCertificate(t *testing.T) {
	t.Parallel()

	server, _ := newTLSServer(t)

	// The system roots do not trust the test certificate.
	s := NewService(nil)
	s.roots = x509.NewCertPool()

	stream := newFakeStream[diagnostics.HTTPCheckResponse](t)
	require.NoError(t, s.HTTPCheck(&diagnostics.HTTPCheckRequest{Url: server.URL}, stream))

	steps, result := checkSteps(t, stream.sent)
	require.Len(t, steps, 2)

	tlsStep := steps[1]
	assert.Equal(t, diagnostics.HTTPCheckPhase_HTTP_CHECK_PHASE_TLS, tlsStep.GetPhase())
	assert.NotEmpty(t, tlsStep.GetError())
	assert.False(t, tlsStep.GetTls().GetVerified())
	assert.NotEmpty(t, tlsStep.GetTls().GetVerifyError())
	assert.NotEmpty(t, tlsStep.GetTls().GetCertificates(), "the certificates are reported even when they do not verify")
	assert.False(t, result.GetSuccess())
	assert.True(t, strings.HasPrefix(result.GetError(), "TLS handshake: "), result.GetError())

	// With insecure_skip_verify the check goes on and still reports the failed verification.
	stream = newFakeStream[diagnostics.HTTPCheckResponse](t)
	require.NoError(t, s.HTTPCheck(&diagnostics.HTTPCheckRequest{Url: server.URL, InsecureSkipVerify: true}, stream))

	steps, result = checkSteps(t, stream.sent)
	assert.True(t, result.GetSuccess(), result.GetError())
	assert.False(t, steps[1].GetTls().GetVerified())
	assert.NotEmpty(t, steps[1].GetTls().GetVerifyError())
}

func TestHTTPCheckTCPAndTLSOnly(t *testing.T) {
	t.Parallel()

	server, roots := newTLSServer(t)
	host := strings.TrimPrefix(server.URL, "https://")

	s := NewService(nil)
	s.roots = roots

	stream := newFakeStream[diagnostics.HTTPCheckResponse](t)
	require.NoError(t, s.HTTPCheck(&diagnostics.HTTPCheckRequest{Url: "tls://" + host}, stream))

	steps, result := checkSteps(t, stream.sent)
	assert.Equal(t, []diagnostics.HTTPCheckPhase{
		diagnostics.HTTPCheckPhase_HTTP_CHECK_PHASE_CONNECT,
		diagnostics.HTTPCheckPhase_HTTP_CHECK_PHASE_TLS,
	}, phases(steps))
	assert.True(t, result.GetSuccess(), result.GetError())
	assert.Empty(t, steps[1].GetTls().GetAlpn(), "ALPN is offered only for HTTP")

	stream = newFakeStream[diagnostics.HTTPCheckResponse](t)
	require.NoError(t, s.HTTPCheck(&diagnostics.HTTPCheckRequest{Url: "tcp://" + host}, stream))

	steps, result = checkSteps(t, stream.sent)
	assert.Equal(t, []diagnostics.HTTPCheckPhase{diagnostics.HTTPCheckPhase_HTTP_CHECK_PHASE_CONNECT}, phases(steps))
	assert.True(t, result.GetSuccess())
}

func TestHTTPCheckConnectionRefused(t *testing.T) {
	t.Parallel()

	// Take a free port and close it, so nothing listens there.
	l, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)

	addr := l.Addr().String()
	require.NoError(t, l.Close())

	s := NewService(nil)
	stream := newFakeStream[diagnostics.HTTPCheckResponse](t)
	require.NoError(t, s.HTTPCheck(&diagnostics.HTTPCheckRequest{Url: "http://" + addr}, stream))

	steps, result := checkSteps(t, stream.sent)
	require.Len(t, steps, 1)
	assert.Contains(t, steps[0].GetError(), "refused")
	assert.False(t, result.GetSuccess())
	assert.True(t, strings.HasPrefix(result.GetError(), "TCP connect: "), result.GetError())
}

func TestParseHTTPTarget(t *testing.T) {
	t.Parallel()

	target, err := parseHTTPTarget("https://registry.example/v2/")
	require.NoError(t, err)
	assert.Equal(t, uint16(443), target.port)
	assert.True(t, target.useTLS)
	assert.True(t, target.isHTTP)

	target, err = parseHTTPTarget("http://[2001:db8::1]:8080/healthz")
	require.NoError(t, err)
	assert.Equal(t, "2001:db8::1", target.host)
	assert.Equal(t, uint16(8080), target.port)

	for _, raw := range []string{"", "ftp://host/", "tcp://host", "tls://host", "https:///path", "http://host:99999/"} {
		_, err = parseHTTPTarget(raw)
		assert.Equal(t, codes.InvalidArgument, status.Code(err), "url %q", raw)
	}
}
