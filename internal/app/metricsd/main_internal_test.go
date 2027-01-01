// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package metricsd

import (
	"context"
	"net/netip"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/siderolabs/talos/internal/app/metricsd/collector"
	"github.com/siderolabs/talos/pkg/machinery/api/machine"
)

func TestParseArguments(t *testing.T) {
	args, err := parseArguments([]string{"--listen=10.0.0.5:9100", "--listen=[fd00::5]:9100", "--allow=10.0.0.0/8", "--allow=fd00::/8"})
	require.NoError(t, err)

	assert.Equal(t, arguments{
		listen:  []netip.AddrPort{netip.MustParseAddrPort("10.0.0.5:9100"), netip.MustParseAddrPort("[fd00::5]:9100")},
		allowed: []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("fd00::/8")},
	}, args)

	args, err = parseArguments([]string{"--listen=10.0.0.5:9100", "--allow=10.0.0.0/8", "--tls", "--client-ca"})
	require.NoError(t, err)
	assert.True(t, args.tls)
	assert.True(t, args.clientCA)

	for _, bad := range [][]string{
		{"--listen=10.0.0.5:9100", "--allow=10.0.0.0/8", "--client-ca"},
		nil,
		{"--listen=10.0.0.5:9100"},
		{"--allow=10.0.0.0/8"},
		{"--listen=10.0.0.5", "--allow=10.0.0.0/8"},
		{"--listen=10.0.0.5:9100", "--allow=10.0.0.5"},
	} {
		_, err = parseArguments(bad)
		assert.Error(t, err, bad)
	}
}

type fakeMachined struct {
	machine.MachineServiceClient

	roles []string
}

func (f *fakeMachined) ServiceList(ctx context.Context, _ *emptypb.Empty, _ ...grpc.CallOption) (*machine.ServiceListResponse, error) {
	md, _ := metadata.FromOutgoingContext(ctx)
	f.roles = md.Get("talos-role")

	return &machine.ServiceListResponse{Messages: []*machine.ServiceList{{Services: []*machine.ServiceInfo{
		{Id: "etcd", State: "Running", Health: &machine.ServiceHealth{Healthy: false}},
		{Id: "kubelet", State: "Running", Health: &machine.ServiceHealth{Healthy: true}},
		{Id: "trustd", State: "Waiting", Health: &machine.ServiceHealth{Unknown: true}},
	}}}}, nil
}

func TestMachinedServices(t *testing.T) {
	var machined fakeMachined

	services, err := machinedServices(&machined)(t.Context())
	require.NoError(t, err)

	assert.Equal(t, []collector.Service{
		{ID: "etcd", State: "Running", Healthy: new(false)},
		{ID: "kubelet", State: "Running", Healthy: new(true)},
		{ID: "trustd", State: "Waiting"},
	}, services)
	assert.Equal(t, []string{"os:reader"}, machined.roles)
}
