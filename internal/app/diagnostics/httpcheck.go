// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package diagnostics

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/siderolabs/talos/pkg/machinery/api/heimdall/diagnostics"
)

// httpTarget is the parsed endpoint of an HTTP check.
type httpTarget struct {
	url    *url.URL
	host   string
	port   string
	useTLS bool
	isHTTP bool
}

// parseHTTPTarget checks the URL of a request and fills in the default port.
//
//nolint:gocyclo,cyclop // a flat sequence of checks reads better than helpers split apart
func parseHTTPTarget(raw string) (httpTarget, error) {
	if raw == "" {
		return httpTarget{}, status.Error(codes.InvalidArgument, "url is empty; give http://, https://, tcp://host:port or tls://host:port")
	}

	u, err := url.Parse(raw)
	if err != nil {
		return httpTarget{}, status.Errorf(codes.InvalidArgument, "parsing url %q: %v", raw, err)
	}

	t := httpTarget{url: u, host: u.Hostname(), port: u.Port()}

	switch u.Scheme {
	case "http":
		t.isHTTP = true
		t.port = cmpOr(t.port, "80")
	case "https":
		t.isHTTP, t.useTLS = true, true
		t.port = cmpOr(t.port, "443")
	case "tcp":
	case "tls":
		t.useTLS = true
	default:
		return httpTarget{}, status.Errorf(codes.InvalidArgument, "url %q has the scheme %q; use http, https, tcp or tls", raw, u.Scheme)
	}

	if t.host == "" {
		return httpTarget{}, status.Errorf(codes.InvalidArgument, "url %q has no host", raw)
	}

	if t.port == "" {
		return httpTarget{}, status.Errorf(codes.InvalidArgument, "url %q has no port; %s:// needs one, such as %s://%s:443", raw, u.Scheme, u.Scheme, t.host)
	}

	if port, err := strconv.ParseUint(t.port, 10, 16); err != nil || port == 0 {
		return httpTarget{}, status.Errorf(codes.InvalidArgument, "url %q has an invalid port %q", raw, t.port)
	}

	return t, nil
}

func cmpOr(v, def string) string {
	if v == "" {
		return def
	}

	return v
}

// httpCheck runs the steps of one check and sends them to the client.
type httpCheck struct {
	srv    diagnostics.Diagnostics_HTTPCheckServer
	result *diagnostics.HTTPCheckResult
}

// step sends a finished step. A step with an error also fails the check.
func (c *httpCheck) step(step *diagnostics.HTTPCheckStep) error {
	if step.GetError() != "" {
		c.result.Error = fmt.Sprintf("%s: %s", phaseName(step.GetPhase()), step.GetError())
	}

	return sendError(c.srv.Send(&diagnostics.HTTPCheckResponse{Event: &diagnostics.HTTPCheckResponse_Step{Step: step}}))
}

func phaseName(phase diagnostics.HTTPCheckPhase) string {
	switch phase {
	case diagnostics.HTTPCheckPhase_HTTP_CHECK_PHASE_DNS:
		return "name lookup"
	case diagnostics.HTTPCheckPhase_HTTP_CHECK_PHASE_CONNECT:
		return "TCP connect"
	case diagnostics.HTTPCheckPhase_HTTP_CHECK_PHASE_TLS:
		return "TLS handshake"
	case diagnostics.HTTPCheckPhase_HTTP_CHECK_PHASE_FIRST_BYTE:
		return "HTTP request"
	case diagnostics.HTTPCheckPhase_HTTP_CHECK_PHASE_BODY:
		return "reading the response body"
	case diagnostics.HTTPCheckPhase_HTTP_CHECK_PHASE_UNSPECIFIED:
	}

	return "check"
}

// HTTPCheck implements diagnostics.DiagnosticsServer.
//
// The check runs every step by hand rather than through an HTTP client, so the
// time of each step is measured on its own and a failing step is named. It
// speaks HTTP/1.1 only and does not follow redirects.
func (s *Service) HTTPCheck(req *diagnostics.HTTPCheckRequest, srv diagnostics.Diagnostics_HTTPCheckServer) error {
	target, err := parseHTTPTarget(req.GetUrl())
	if err != nil {
		return err
	}

	timeout, err := durationOr("timeout", req.GetTimeout(), defaultHTTPWait, time.Millisecond, maxHTTPWait)
	if err != nil {
		return err
	}

	source, err := parseSource(req.GetSource())
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(srv.Context(), timeout)
	defer cancel()

	check := &httpCheck{srv: srv, result: &diagnostics.HTTPCheckResult{}}
	start := time.Now()

	if err = s.runHTTPCheck(ctx, req, target, source, check); err != nil {
		return err
	}

	check.result.Total = durationpb.New(time.Since(start))
	check.result.Success = check.result.GetError() == ""

	return sendError(srv.Send(&diagnostics.HTTPCheckResponse{Event: &diagnostics.HTTPCheckResponse_Result{Result: check.result}}))
}

// runHTTPCheck runs the steps until one fails. It returns an error only when the
// client cannot be told about a step; a failed step is recorded in the result.
//
//nolint:gocyclo,cyclop
func (s *Service) runHTTPCheck(ctx context.Context, req *diagnostics.HTTPCheckRequest, target httpTarget, source netip.Addr, check *httpCheck) error {
	// Name lookup.
	addr, err := netip.ParseAddr(target.host)
	if err == nil {
		addr = addr.Unmap()
	} else {
		stepStart := time.Now()

		addr, err = s.resolveTarget(ctx, target.host, req.GetFamily(), source)

		step := &diagnostics.HTTPCheckStep{
			Phase:    diagnostics.HTTPCheckPhase_HTTP_CHECK_PHASE_DNS,
			Duration: durationpb.New(time.Since(stepStart)),
		}

		if err != nil {
			step.Error = status.Convert(err).Message()

			return check.step(step)
		}

		step.Detail = addr.String()

		if err = check.step(step); err != nil {
			return err
		}
	}

	// TCP connect.
	port, _ := strconv.ParseUint(target.port, 10, 16) //nolint:errcheck // checked by parseHTTPTarget
	remote := netip.AddrPortFrom(addr, uint16(port))

	dialer := net.Dialer{}
	if source.IsValid() {
		dialer.LocalAddr = net.TCPAddrFromAddrPort(netip.AddrPortFrom(source, 0))
	}

	stepStart := time.Now()
	conn, err := dialer.DialContext(ctx, "tcp", remote.String())
	step := &diagnostics.HTTPCheckStep{
		Phase:    diagnostics.HTTPCheckPhase_HTTP_CHECK_PHASE_CONNECT,
		Duration: durationpb.New(time.Since(stepStart)),
		Detail:   remote.String(),
	}

	if err != nil {
		step.Error = err.Error()

		return check.step(step)
	}

	defer conn.Close() //nolint:errcheck

	check.result.RemoteAddress = remote.String()

	if deadline, ok := ctx.Deadline(); ok {
		conn.SetDeadline(deadline) //nolint:errcheck
	}

	if err = check.step(step); err != nil {
		return err
	}

	// TLS handshake.
	if target.useTLS {
		var (
			tlsConn *tls.Conn
			info    *diagnostics.TLSInfo
		)

		stepStart = time.Now()
		tlsConn, info, err = handshake(ctx, conn, target, req, s.roots)

		step = &diagnostics.HTTPCheckStep{
			Phase:    diagnostics.HTTPCheckPhase_HTTP_CHECK_PHASE_TLS,
			Duration: durationpb.New(time.Since(stepStart)),
			Tls:      info,
		}

		if err != nil {
			step.Error = err.Error()

			return check.step(step)
		}

		step.Detail = info.GetVersion()
		conn = tlsConn

		if err = check.step(step); err != nil {
			return err
		}
	}

	if !target.isHTTP {
		return nil
	}

	// HTTP request, up to the response headers.
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, target.url.String(), nil)
	if err != nil {
		return status.Errorf(codes.InvalidArgument, "building the request for %q: %v", target.url, err)
	}

	httpReq.Close = true
	httpReq.Header.Set("User-Agent", "heimdall-diagnostics")

	stepStart = time.Now()

	resp, err := roundTrip(conn, httpReq)

	step = &diagnostics.HTTPCheckStep{
		Phase:    diagnostics.HTTPCheckPhase_HTTP_CHECK_PHASE_FIRST_BYTE,
		Duration: durationpb.New(time.Since(stepStart)),
	}

	if err != nil {
		step.Error = err.Error()

		return check.step(step)
	}

	defer resp.Body.Close() //nolint:errcheck

	step.Detail = resp.Status
	check.result.StatusCode = uint32(resp.StatusCode)
	check.result.Status = resp.Status
	check.result.Protocol = resp.Proto
	check.result.Location = resp.Header.Get("Location")

	if err = check.step(step); err != nil {
		return err
	}

	// Response body.
	stepStart = time.Now()
	n, err := io.Copy(io.Discard, io.LimitReader(resp.Body, maxHTTPBodyBytes))

	check.result.BodyBytes = n

	step = &diagnostics.HTTPCheckStep{
		Phase:    diagnostics.HTTPCheckPhase_HTTP_CHECK_PHASE_BODY,
		Duration: durationpb.New(time.Since(stepStart)),
		Detail:   fmt.Sprintf("%d bytes", n),
	}

	if err != nil {
		step.Error = err.Error()
	}

	return check.step(step)
}

// roundTrip writes the request to conn and reads the response headers.
func roundTrip(conn net.Conn, req *http.Request) (*http.Response, error) {
	if err := req.Write(conn); err != nil {
		return nil, fmt.Errorf("sending the request: %w", err)
	}

	resp, err := http.ReadResponse(bufio.NewReader(conn), req)
	if err != nil {
		return nil, fmt.Errorf("reading the response: %w", err)
	}

	return resp, nil
}

// handshake runs the TLS handshake. It always verifies the certificate chain
// against the node's root certificates and reports the result; the handshake
// fails on a bad chain unless the request skips verification.
func handshake(ctx context.Context, conn net.Conn, target httpTarget, req *diagnostics.HTTPCheckRequest, roots *x509.CertPool) (*tls.Conn, *diagnostics.TLSInfo, error) {
	serverName := cmpOr(req.GetServerName(), target.host)
	info := &diagnostics.TLSInfo{}

	cfg := &tls.Config{
		ServerName: serverName,
		RootCAs:    roots,
		// Without insecure_skip_verify, crypto/tls verifies the chain itself; when
		// it fails, the handshake error carries the certificates for the report.
		// With it, VerifyConnection still verifies the chain, to report the result.
		InsecureSkipVerify: req.GetInsecureSkipVerify(), //nolint:gosec // the client asked for it explicitly
		VerifyConnection: func(cs tls.ConnectionState) error {
			info.Certificates = describeCertificates(cs.PeerCertificates)

			if !req.GetInsecureSkipVerify() {
				// crypto/tls has verified the chain before calling this function.
				info.Verified = true

				return nil
			}

			if verifyErr := verifyChain(cs.PeerCertificates, serverName, roots); verifyErr != nil {
				info.VerifyError = verifyErr.Error()
			} else {
				info.Verified = true
			}

			return nil
		},
	}

	if target.isHTTP {
		cfg.NextProtos = []string{"http/1.1"}
	}

	tlsConn := tls.Client(conn, cfg)

	if err := tlsConn.HandshakeContext(ctx); err != nil {
		if verifyErr, ok := errors.AsType[*tls.CertificateVerificationError](err); ok {
			info.Certificates = describeCertificates(verifyErr.UnverifiedCertificates)
			info.VerifyError = verifyErr.Err.Error()

			return nil, info, fmt.Errorf("the certificate of %s does not verify: %w", serverName, verifyErr.Err)
		}

		return nil, info, err
	}

	cs := tlsConn.ConnectionState()

	info.Version = tls.VersionName(cs.Version)
	info.CipherSuite = tls.CipherSuiteName(cs.CipherSuite)
	info.Alpn = cs.NegotiatedProtocol

	return tlsConn, info, nil
}

// verifyChain verifies the certificates the server sent against roots, or
// against the system roots when roots is nil.
func verifyChain(certs []*x509.Certificate, serverName string, roots *x509.CertPool) error {
	if len(certs) == 0 {
		return errors.New("the server sent no certificate")
	}

	intermediates := x509.NewCertPool()

	for _, cert := range certs[1:] {
		intermediates.AddCert(cert)
	}

	_, err := certs[0].Verify(x509.VerifyOptions{
		DNSName:       serverName,
		Intermediates: intermediates,
		Roots:         roots,
	})

	return err
}

func describeCertificates(certs []*x509.Certificate) []*diagnostics.Certificate {
	out := make([]*diagnostics.Certificate, 0, len(certs))

	for _, cert := range certs {
		ips := make([]string, 0, len(cert.IPAddresses))

		for _, ip := range cert.IPAddresses {
			ips = append(ips, ip.String())
		}

		out = append(out, &diagnostics.Certificate{
			Subject:     cert.Subject.String(),
			Issuer:      cert.Issuer.String(),
			NotBefore:   timestamppb.New(cert.NotBefore),
			NotAfter:    timestamppb.New(cert.NotAfter),
			DnsNames:    cert.DNSNames,
			IpAddresses: ips,
		})
	}

	return out
}
