// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package nodeapi

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"go.uber.org/zap"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"

	diagnosticsapi "github.com/siderolabs/talos/pkg/machinery/api/heimdall/diagnostics"
)

// serveDiagnostics runs a network check (ping, traceroute or resolve) from the named node and
// streams its output as newline-delimited JSON, one message per line.
//
// Query parameters map to the gRPC request fields:
//
//	ping:        target, count, interval, timeout, size, interface, source, family, ttl
//	traceroute:  target, protocol, maxHops, probes, timeout, port, interface, source, family
//	resolve:     name, types (comma-separated), server, allServers, timeout
func (s *Server) serveDiagnostics(w http.ResponseWriter, r *http.Request, c *caller, req *request) {
	ctx := r.Context()

	t, err := s.resolve(ctx, c, req)
	if err != nil {
		s.writeError(w, err)

		return
	}

	if !t.Local {
		path := resourcePath(req.kind.Plural, req.name, req.subresource)

		resp, err := s.forward(ctx, t, c, req.kind.nodeRole(verbGet, req.subresource), http.MethodGet, path, r.URL.Query(), nil)
		if err != nil {
			s.writeError(w, err)

			return
		}
		defer resp.Body.Close() //nolint:errcheck

		copyResponse(w, resp)

		return
	}

	recv, err := s.startCheck(ctx, req.subresource, r.URL.Query())
	if err != nil {
		s.writeError(w, err)

		return
	}

	s.streamMessages(w, recv)
}

// messageReader returns the next message of a network check, and io.EOF after the last one.
type messageReader func() (proto.Message, error)

// startCheck starts a network check with the parameters of the query.
func (s *Server) startCheck(ctx context.Context, check string, query url.Values) (messageReader, error) {
	client := s.local.machine.Diagnostics()
	p := &params{query: query}

	switch check {
	case subresourcePing:
		if req := p.ping(); p.err == nil {
			return readerOf(client.Ping(ctx, req))
		}
	case subresourceTraceroute:
		if req := p.traceroute(); p.err == nil {
			return readerOf(client.Traceroute(ctx, req))
		}
	case subresourceResolve:
		if req := p.resolve(); p.err == nil {
			return readerOf(client.Resolve(ctx, req))
		}
	default:
		return nil, badRequest("unknown network check %q", check)
	}

	return nil, p.err
}

// readerOf returns a reader of the messages of a stream that was just opened.
func readerOf[T any, M interface {
	*T
	proto.Message
}](stream grpc.ServerStreamingClient[T], err error) (messageReader, error) {
	if err != nil {
		return nil, fmt.Errorf("starting the network check: %w", err)
	}

	return func() (proto.Message, error) {
		msg, err := stream.Recv()

		return M(msg), err
	}, nil
}

// streamMessages writes the messages of a check as JSON, one per line, and flushes after each, so that
// the client sees the results as they arrive. It waits for the first message before it sends the
// headers, so that an error at the start still reaches the client as an HTTP error. A later error is
// the last line, in the field "error".
func (s *Server) streamMessages(w http.ResponseWriter, recv func() (proto.Message, error)) {
	msg, err := recv()
	if err != nil && !errors.Is(err, io.EOF) {
		s.writeError(w, badRequest("the network check failed: %s", err))

		return
	}

	w.Header().Set("Content-Type", "application/x-ndjson")
	w.WriteHeader(http.StatusOK)

	flusher := http.NewResponseController(w)

	for ; err == nil; msg, err = recv() {
		line, merr := protojson.Marshal(msg)
		if merr != nil {
			s.logger.Error("encoding a diagnostics message", zap.Error(merr))

			return
		}

		if _, werr := w.Write(append(line, '\n')); werr != nil {
			return // the client is gone
		}

		if ferr := flusher.Flush(); ferr != nil {
			return
		}
	}

	if !errors.Is(err, io.EOF) {
		fmt.Fprintf(w, "{\"error\":%q}\n", err.Error()) //nolint:errcheck // the client may be gone
	}
}

// params reads typed query parameters and keeps the first error, so that a request can be built in
// one expression. A parameter that is absent has the zero value, which means the default of machined.
type params struct {
	query url.Values
	err   error
}

func (p *params) ping() *diagnosticsapi.PingRequest {
	return &diagnosticsapi.PingRequest{
		Target:    p.required("target"),
		Count:     p.number("count"),
		Interval:  p.duration("interval"),
		Timeout:   p.duration("timeout"),
		Size:      p.number("size"),
		Interface: p.query.Get("interface"),
		Source:    p.query.Get("source"),
		Family:    p.family("family"),
		Ttl:       p.number("ttl"),
	}
}

func (p *params) traceroute() *diagnosticsapi.TracerouteRequest {
	return &diagnosticsapi.TracerouteRequest{
		Target:    p.required("target"),
		Protocol:  p.protocol("protocol"),
		MaxHops:   p.number("maxHops"),
		Probes:    p.number("probes"),
		Timeout:   p.duration("timeout"),
		Port:      p.number("port"),
		Interface: p.query.Get("interface"),
		Source:    p.query.Get("source"),
		Family:    p.family("family"),
	}
}

func (p *params) resolve() *diagnosticsapi.ResolveRequest {
	return &diagnosticsapi.ResolveRequest{
		Name:       p.required("name"),
		Types:      splitList(p.query.Get("types")),
		Server:     p.query.Get("server"),
		AllServers: p.query.Get("allServers") == "true",
		Timeout:    p.duration("timeout"),
	}
}

func (p *params) failf(format string, args ...any) {
	if p.err == nil {
		p.err = badRequest(format, args...)
	}
}

func (p *params) required(key string) string {
	value := p.query.Get(key)
	if value == "" {
		p.failf("the parameter %s is required", key)
	}

	return value
}

func (p *params) number(key string) uint32 {
	value := p.query.Get(key)
	if value == "" {
		return 0
	}

	n, err := strconv.ParseUint(value, 10, 32)
	if err != nil {
		p.failf("%s must be a number from 0 to 4294967295, not %q", key, value)
	}

	return uint32(n)
}

func (p *params) duration(key string) *durationpb.Duration {
	value := p.query.Get(key)
	if value == "" {
		return nil
	}

	d, err := time.ParseDuration(value)
	if err != nil {
		p.failf("%s must be a duration such as 500ms or 2s, not %q", key, value)
	}

	return durationpb.New(d)
}

func (p *params) family(key string) diagnosticsapi.AddressFamily {
	switch value := p.query.Get(key); value {
	case "", "any":
		return diagnosticsapi.AddressFamily_ADDRESS_FAMILY_ANY
	case "ipv4", "4":
		return diagnosticsapi.AddressFamily_ADDRESS_FAMILY_IPV4
	case "ipv6", "6":
		return diagnosticsapi.AddressFamily_ADDRESS_FAMILY_IPV6
	default:
		p.failf("%s must be any, ipv4 or ipv6, not %q", key, value)

		return diagnosticsapi.AddressFamily_ADDRESS_FAMILY_ANY
	}
}

func (p *params) protocol(key string) diagnosticsapi.TracerouteProtocol {
	switch value := p.query.Get(key); value {
	case "", "udp":
		return diagnosticsapi.TracerouteProtocol_TRACEROUTE_PROTOCOL_UDP
	case "icmp":
		return diagnosticsapi.TracerouteProtocol_TRACEROUTE_PROTOCOL_ICMP
	default:
		p.failf("%s must be udp or icmp, not %q", key, value)

		return diagnosticsapi.TracerouteProtocol_TRACEROUTE_PROTOCOL_UDP
	}
}

// splitList splits a comma-separated parameter and drops empty entries.
func splitList(value string) []string {
	var parts []string

	for part := range strings.SplitSeq(value, ",") {
		if part = strings.TrimSpace(part); part != "" {
			parts = append(parts, part)
		}
	}

	return parts
}
