// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package main

import (
	"cmp"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/durationpb"

	diagnosticsapi "github.com/siderolabs/talos/pkg/machinery/api/heimdall/diagnostics"
)

// Addresses that the network checks report; they are reserved for documentation.
const (
	routerIP   = "192.0.2.1"
	targetIP   = "198.51.100.7"
	nameServer = "192.0.2.53:53"
)

// diagnostics is a mock of the network checks. It sends nothing to the network, but it takes as long as
// the real checks.
type diagnostics struct {
	diagnosticsapi.UnimplementedDiagnosticsServer
}

// Ping implements the diagnostics API.
func (*diagnostics) Ping(req *diagnosticsapi.PingRequest, stream grpc.ServerStreamingServer[diagnosticsapi.PingResponse]) error {
	count := cmp.Or(req.GetCount(), 4)

	interval := time.Second
	if req.GetInterval() != nil {
		interval = req.GetInterval().AsDuration()
	}

	rtt := durationpb.New(2 * time.Millisecond)

	events := []*diagnosticsapi.PingResponse{{Event: &diagnosticsapi.PingResponse_Start{
		Start: &diagnosticsapi.PingStart{Target: req.GetTarget(), Address: targetIP, Size: 56},
	}}}

	for i := range count {
		events = append(events, &diagnosticsapi.PingResponse{Event: &diagnosticsapi.PingResponse_Reply{
			Reply: &diagnosticsapi.PingReply{Sequence: i + 1, From: targetIP, Rtt: rtt, Ttl: 63, Bytes: 64},
		}})
	}

	events = append(events, &diagnosticsapi.PingResponse{Event: &diagnosticsapi.PingResponse_Summary{
		Summary: &diagnosticsapi.PingSummary{Sent: count, Received: count, RttMin: rtt, RttAvg: rtt, RttMax: rtt, RttStddev: durationpb.New(0)},
	}})

	return sendEvents(stream, interval, events)
}

// Traceroute implements the diagnostics API.
func (*diagnostics) Traceroute(req *diagnosticsapi.TracerouteRequest, stream grpc.ServerStreamingServer[diagnosticsapi.TracerouteResponse]) error {
	events := []*diagnosticsapi.TracerouteResponse{{Event: &diagnosticsapi.TracerouteResponse_Start{
		Start: &diagnosticsapi.TracerouteStart{
			Target: req.GetTarget(), Address: targetIP, MaxHops: cmp.Or(req.GetMaxHops(), 30), Protocol: req.GetProtocol(),
		},
	}}}

	for i, from := range []string{routerIP, targetIP} {
		events = append(events, &diagnosticsapi.TracerouteResponse{Event: &diagnosticsapi.TracerouteResponse_Hop{
			Hop: &diagnosticsapi.TracerouteHop{
				Ttl:     uint32(i) + 1,
				Probes:  []*diagnosticsapi.TracerouteProbe{{From: from, Rtt: durationpb.New(time.Millisecond)}},
				Reached: from == targetIP,
			},
		}})
	}

	return sendEvents(stream, 100*time.Millisecond, events)
}

// Resolve implements the diagnostics API.
func (*diagnostics) Resolve(req *diagnosticsapi.ResolveRequest, stream grpc.ServerStreamingServer[diagnosticsapi.ResolveResponse]) error {
	types := req.GetTypes()
	if len(types) == 0 {
		types = []string{"A", "AAAA"}
	}

	events := make([]*diagnosticsapi.ResolveResponse, 0, len(types))

	for _, recordType := range types {
		event := &diagnosticsapi.ResolveResponse{
			Server: cmp.Or(req.GetServer(), nameServer), Type: recordType, Rtt: durationpb.New(time.Millisecond), Rcode: "NOERROR", Answered: true,
		}

		if recordType == "A" {
			event.Records = []*diagnosticsapi.ResolveRecord{{Name: req.GetName(), Type: recordType, Ttl: 300, Value: targetIP}}
		}

		events = append(events, event)
	}

	return sendEvents(stream, 0, events)
}

// sendEvents sends the events with a pause after each.
func sendEvents[T any](stream grpc.ServerStreamingServer[T], interval time.Duration, events []*T) error {
	for _, event := range events {
		if err := stream.Send(event); err != nil {
			return err //nolint:wrapcheck // the client is gone
		}

		if err := pause(stream.Context(), interval); err != nil {
			return err
		}
	}

	return nil
}
