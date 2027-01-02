// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package nodeapi

import (
	"net"
	"net/http"
	"testing"

	"github.com/gopacket/gopacket"
	"github.com/gopacket/gopacket/layers"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap/zaptest"
	"golang.org/x/net/bpf"

	"github.com/siderolabs/talos/pkg/machinery/config/machine"
	"github.com/siderolabs/talos/pkg/machinery/nethelpers"
	"github.com/siderolabs/talos/pkg/machinery/resources/network"
)

// packet builds a packet from its layers.
func packet(t *testing.T, parts ...gopacket.SerializableLayer) []byte {
	t.Helper()

	buf := gopacket.NewSerializeBuffer()
	require.NoError(t, gopacket.SerializeLayers(buf, gopacket.SerializeOptions{FixLengths: true}, parts...))

	return buf.Bytes()
}

func ethernet(next layers.EthernetType) *layers.Ethernet {
	return &layers.Ethernet{SrcMAC: make(net.HardwareAddr, 6), DstMAC: make(net.HardwareAddr, 6), EthernetType: next}
}

func ipv4(next layers.IPProtocol, options ...layers.IPv4Option) *layers.IPv4 {
	return &layers.IPv4{
		Version: 4, TTL: 64, Protocol: next, Options: options,
		SrcIP: net.IPv4(192, 0, 2, 1), DstIP: net.IPv4(192, 0, 2, 2),
	}
}

func ipv6(next layers.IPProtocol) *layers.IPv6 {
	return &layers.IPv6{
		Version: 6, HopLimit: 64, NextHeader: next,
		SrcIP: net.ParseIP("2001:db8::1"), DstIP: net.ParseIP("2001:db8::2"),
	}
}

func tcp(from, to layers.TCPPort) *layers.TCP {
	return &layers.TCP{SrcPort: from, DstPort: to}
}

// TestPacketCaptureLeavesNodeAPIOut runs the filter that machined gets on packets of both kinds.
// Otherwise a capture would record itself.
func TestPacketCaptureLeavesNodeAPIOut(t *testing.T) {
	t.Parallel()

	const snapLen = 64

	option := layers.IPv4Option{OptionType: 7, OptionLength: 8, OptionData: make([]byte, 6)}
	data := gopacket.Payload("data")

	onEthernet := map[string]struct {
		packet []byte
		want   int
	}{
		"from nodeapi":       {packet(t, ethernet(layers.EthernetTypeIPv4), ipv4(layers.IPProtocolTCP), tcp(Port, 1234), data), 0},
		"to nodeapi":         {packet(t, ethernet(layers.EthernetTypeIPv4), ipv4(layers.IPProtocolTCP), tcp(1234, Port)), 0},
		"with IP options":    {packet(t, ethernet(layers.EthernetTypeIPv4), ipv4(layers.IPProtocolTCP, option), tcp(Port, 1234)), 0},
		"from nodeapi, IPv6": {packet(t, ethernet(layers.EthernetTypeIPv6), ipv6(layers.IPProtocolTCP), tcp(Port, 1234)), 0},
		"to nodeapi, IPv6":   {packet(t, ethernet(layers.EthernetTypeIPv6), ipv6(layers.IPProtocolTCP), tcp(1234, Port)), 0},
		"other TCP":          {packet(t, ethernet(layers.EthernetTypeIPv4), ipv4(layers.IPProtocolTCP), tcp(443, 1234)), snapLen},
		"other TCP, IPv6":    {packet(t, ethernet(layers.EthernetTypeIPv6), ipv6(layers.IPProtocolTCP), tcp(443, 1234)), snapLen},
		"UDP":                {packet(t, ethernet(layers.EthernetTypeIPv4), ipv4(layers.IPProtocolUDP), &layers.UDP{SrcPort: Port, DstPort: 1234}), snapLen},
		"UDP, IPv6":          {packet(t, ethernet(layers.EthernetTypeIPv6), ipv6(layers.IPProtocolUDP), &layers.UDP{SrcPort: Port, DstPort: 1234}), snapLen},
		"ARP": {
			packet(t, ethernet(layers.EthernetTypeARP), &layers.ARP{
				AddrType: layers.LinkTypeEthernet, Protocol: layers.EthernetTypeIPv4, HwAddressSize: 6, ProtAddressSize: 4, Operation: layers.ARPRequest,
				SourceHwAddress: make([]byte, 6), SourceProtAddress: make([]byte, 4), DstHwAddress: make([]byte, 6), DstProtAddress: make([]byte, 4),
			}),
			snapLen,
		},
	}

	node := newNode(t, "worker-1", machine.TypeWorker)

	for name, kind := range map[string]nethelpers.LinkType{"ether0": nethelpers.LinkEther, "tunnel0": nethelpers.LinkNone} {
		link := network.NewLinkStatus(network.NamespaceName, name)
		link.TypedSpec().Type = kind
		require.NoError(t, node.st.Create(t.Context(), link))
	}

	s := NewServer(node, zaptest.NewLogger(t))

	for _, link := range []string{"ether0", "tunnel0"} {
		w := serve(t, s, nodeRequest(http.MethodGet, "/apis/"+GroupVersion+"/packetcaptures/worker-1/proxy?snapLen=64&interface="+link, "os:operator", ""))
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	}

	require.Len(t, node.captures, 2)

	ethernetFilter, tunnelFilter := captureVM(t, node, 0), captureVM(t, node, 1)

	for name, test := range onEthernet {
		got, err := ethernetFilter.Run(test.packet)
		require.NoError(t, err, name)
		assert.Equal(t, test.want, got, name)

		if name == "ARP" {
			continue
		}

		// the same packet without an Ethernet header
		got, err = tunnelFilter.Run(test.packet[14:])
		require.NoError(t, err, name)
		assert.Equal(t, test.want, got, "%s in a tunnel", name)
	}
}

// captureVM returns a machine that runs the filter of a capture as the kernel does.
func captureVM(t *testing.T, node *fakeMachine, capture int) *bpf.VM {
	t.Helper()

	filter := node.captures[capture].GetBpfFilter()
	raw := make([]bpf.RawInstruction, 0, len(filter))

	for _, i := range filter {
		raw = append(raw, bpf.RawInstruction{Op: uint16(i.GetOp()), Jt: uint8(i.GetJt()), Jf: uint8(i.GetJf()), K: i.GetK()})
	}

	program, decoded := bpf.Disassemble(raw)
	require.True(t, decoded)

	vm, err := bpf.NewVM(program)
	require.NoError(t, err)

	return vm
}
