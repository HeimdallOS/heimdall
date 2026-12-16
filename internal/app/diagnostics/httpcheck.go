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
	port   uint16
	useTLS bool
	isHTTP bool
}

// httpScheme says what a check does for a URL scheme.
type httpScheme struct {
	isHTTP, useTLS bool
	// defaultPort is used when the URL has no port; tcp:// and tls:// have none.
	defaultPort string
}

var httpSchemes = map[string]httpScheme{
	"http":  {isHTTP: true, defaultPort: "80"},
	"https": {isHTTP: true, useTLS: true, defaultPort: "443"},
	"tcp":   {},
	"tls":   {useTLS: true},
}

// parseHTTPTarget checks the URL of a request and fills in the default port.
func parseHTTPTarget(raw string) (httpTarget, error) {
	if raw == "" {
		return httpTarget{}, status.Error(codes.InvalidArgument, "url is empty; give http://, https://, tcp://host:port or tls://host:port")
	}

	u, err := url.Parse(raw)
	if err != nil {
		return httpTarget{}, status.Errorf(codes.InvalidArgument, "parsing url %q: %v", raw, err)
	}

	scheme, ok := httpSchemes[u.Scheme]
	if !ok {
		return httpTarget{}, status.Errorf(codes.InvalidArgument, "url %q has the scheme %q; use http, https, tcp or tls", raw, u.Scheme)
	}

	host := u.Hostname()
	if host == "" {
		return httpTarget{}, status.Errorf(codes.InvalidArgument, "url %q has no host", raw)
	}

	rawPort := cmpOr(u.Port(), scheme.defaultPort)
	if rawPort == "" {
		return httpTarget{}, status.Errorf(codes.InvalidArgument, "url %q has no port; %s:// needs one, such as %s://%s:443", raw, u.Scheme, u.Scheme, host)
	}

	port, err := strconv.ParseUint(rawPort, 10, 16)
	if err != nil || port == 0 {
		return httpTarget{}, status.Errorf(codes.InvalidArgument, "url %q has an invalid port %q", raw, rawPort)
	}

	return httpTarget{url: u, host: host, port: uint16(port), useTLS: scheme.useTLS, isHTTP: scheme.isHTTP}, nil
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

	if checkErr := s.runHTTPCheck(ctx, req, target, source, check); checkErr != nil {
		return checkErr
	}

	check.result.Total = durationpb.New(time.Since(start))
	check.result.Success = check.result.GetError() == ""

	return sendError(srv.Send(&diagnostics.HTTPCheckResponse{Event: &diagnostics.HTTPCheckResponse_Result{Result: check.result}}))
}

// runHTTPCheck runs the steps until one fails. It returns an error only when the
// client cannot be told about a step; a failed step is recorded in the result.
//
// Each step function returns ok=false when its step failed, after it has sent
// the failed step, so the check ends there.
func (s *Service) runHTTPCheck(ctx context.Context, req *diagnostics.HTTPCheckRequest, target httpTarget, source netip.Addr, check *httpCheck) error {
	addr, ok, err := s.lookupStep(ctx, req, target, source, check)
	if err != nil || !ok {
		return err
	}

	conn, ok, err := connectStep(ctx, netip.AddrPortFrom(addr, target.port), source, check)
	if err != nil || !ok {
		return err
	}

	defer conn.Close() //nolint:errcheck

	if target.useTLS {
		conn, ok, err = s.handshakeStep(ctx, conn, target, req, check)
		if err != nil || !ok {
			return err
		}
	}

	if !target.isHTTP {
		return nil
	}

	return exchangeStep(ctx, conn, target, check)
}

// exchangeStep sends the HTTP request and reads the response: the headers as
// one step and the body as the next.
func exchangeStep(ctx context.Context, conn net.Conn, target httpTarget, check *httpCheck) error {
	resp, ok, err := requestStep(ctx, conn, target, check)
	if err != nil || !ok {
		return err
	}

	defer resp.Body.Close() //nolint:errcheck

	return bodyStep(resp, check)
}

// lookupStep resolves the host of the target through the node's resolvers. An
// IP address needs no lookup, and the check then reports no lookup step.
func (s *Service) lookupStep(
	ctx context.Context,
	req *diagnostics.HTTPCheckRequest,
	target httpTarget,
	source netip.Addr,
	check *httpCheck,
) (netip.Addr, bool, error) {
	if addr, err := netip.ParseAddr(target.host); err == nil {
		return addr.Unmap(), true, nil
	}

	stepStart := time.Now()
	addr, err := s.resolveTarget(ctx, target.host, req.GetFamily(), source)

	step := &diagnostics.HTTPCheckStep{
		Phase:    diagnostics.HTTPCheckPhase_HTTP_CHECK_PHASE_DNS,
		Duration: durationpb.New(time.Since(stepStart)),
	}

	if err != nil {
		step.Error = status.Convert(err).Message()

		return netip.Addr{}, false, check.step(step)
	}

	step.Detail = addr.String()

	return addr, true, check.step(step)
}

// connectStep opens the TCP connection to remote. The connection lives until
// the deadline of ctx, which bounds the whole check.
func connectStep(ctx context.Context, remote netip.AddrPort, source netip.Addr, check *httpCheck) (net.Conn, bool, error) {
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

		return nil, false, check.step(step)
	}

	check.result.RemoteAddress = remote.String()

	if deadline, ok := ctx.Deadline(); ok {
		// A connection that cannot take a deadline still ends with ctx, through
		// the deadline of every later step, so the error changes nothing.
		conn.SetDeadline(deadline) //nolint:errcheck
	}

	if err = check.step(step); err != nil {
		conn.Close() //nolint:errcheck

		return nil, false, err
	}

	return conn, true, nil
}

// handshakeStep runs the TLS handshake over conn and returns the TLS connection.
func (s *Service) handshakeStep(
	ctx context.Context,
	conn net.Conn,
	target httpTarget,
	req *diagnostics.HTTPCheckRequest,
	check *httpCheck,
) (net.Conn, bool, error) {
	stepStart := time.Now()
	tlsConn, info, err := handshake(ctx, conn, target, req, s.roots)

	step := &diagnostics.HTTPCheckStep{
		Phase:    diagnostics.HTTPCheckPhase_HTTP_CHECK_PHASE_TLS,
		Duration: durationpb.New(time.Since(stepStart)),
		Tls:      info,
	}

	if err != nil {
		step.Error = err.Error()

		return nil, false, check.step(step)
	}

	step.Detail = info.GetVersion()

	return tlsConn, true, check.step(step)
}

// requestStep sends a GET request over conn and reads the response up to the
// end of its headers. The caller closes the body of the response.
func requestStep(ctx context.Context, conn net.Conn, target httpTarget, check *httpCheck) (*http.Response, bool, error) {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, target.url.String(), http.NoBody)
	if err != nil {
		return nil, false, status.Errorf(codes.InvalidArgument, "building the request for %q: %v", target.url, err)
	}

	httpReq.Close = true
	httpReq.Header.Set("User-Agent", "heimdall-diagnostics")

	stepStart := time.Now()
	resp, err := roundTrip(conn, httpReq)

	step := &diagnostics.HTTPCheckStep{
		Phase:    diagnostics.HTTPCheckPhase_HTTP_CHECK_PHASE_FIRST_BYTE,
		Duration: durationpb.New(time.Since(stepStart)),
	}

	if err != nil {
		step.Error = err.Error()

		return nil, false, check.step(step)
	}

	step.Detail = resp.Status
	check.result.StatusCode = uint32(resp.StatusCode)
	check.result.Status = resp.Status
	check.result.Protocol = resp.Proto
	check.result.Location = resp.Header.Get("Location")

	if err = check.step(step); err != nil {
		resp.Body.Close() //nolint:errcheck

		return nil, false, err
	}

	return resp, true, nil
}

// bodyStep reads the body of the response, up to maxHTTPBodyBytes, and discards it.
func bodyStep(resp *http.Response, check *httpCheck) error {
	stepStart := time.Now()
	n, err := io.Copy(io.Discard, io.LimitReader(resp.Body, maxHTTPBodyBytes))

	check.result.BodyBytes = n

	step := &diagnostics.HTTPCheckStep{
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

		return nil, info, fmt.Errorf("handshake with %s: %w", serverName, err)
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

	if _, err := certs[0].Verify(x509.VerifyOptions{
		DNSName:       serverName,
		Intermediates: intermediates,
		Roots:         roots,
	}); err != nil {
		return fmt.Errorf("verifying the certificate of %s: %w", serverName, err)
	}

	return nil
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
