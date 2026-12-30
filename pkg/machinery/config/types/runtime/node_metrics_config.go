// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package runtime

//docgen:jsonschema

import (
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"net/netip"

	"github.com/siderolabs/gen/xslices"

	"github.com/siderolabs/talos/pkg/machinery/config/config"
	"github.com/siderolabs/talos/pkg/machinery/config/internal/registry"
	"github.com/siderolabs/talos/pkg/machinery/config/types/meta"
	"github.com/siderolabs/talos/pkg/machinery/config/validation"
)

// NodeMetricsConfigKind is a node metrics config document kind.
const NodeMetricsConfigKind = "NodeMetricsConfig"

// firstUnprivilegedPort is the first port which a process without capabilities can listen on.
const firstUnprivilegedPort = 1024

func init() {
	registry.Register(NodeMetricsConfigKind, func(version string) config.Document {
		switch version {
		case "v1alpha1": //nolint:goconst
			return &NodeMetricsConfigV1Alpha1{}
		default:
			return nil
		}
	})
}

// Check interfaces.
var (
	_ config.NodeMetricsConfig = &NodeMetricsConfigV1Alpha1{}
	_ config.Validator         = &NodeMetricsConfigV1Alpha1{}
)

// NodeMetricsConfigV1Alpha1 is a node metrics config document.
//
//	description: |
//	  NodeMetricsConfig makes the node serve its operating system metrics to Prometheus.
//
//	  The metrics are available at `/metrics` under the names that node-exporter uses, so that existing
//	  dashboards and alerts keep working. They cover CPU, memory, pressure, disks, filesystems, network,
//	  clock and the state of the services.
//
//	  Without this document the node does not serve them.
//	examples:
//	  - value: exampleNodeMetricsConfigV1Alpha1()
//	alias: NodeMetricsConfig
//	schemaRoot: true
//	schemaMeta: v1alpha1/NodeMetricsConfig
type NodeMetricsConfigV1Alpha1 struct {
	meta.Meta `yaml:",inline"`

	//   description: |
	//     The addresses and ports to listen on, at least one.
	//
	//     Use `[::]:9100` to listen on all addresses of the node. It serves both IPv6 and IPv4, and so does `0.0.0.0:9100`,
	//     so neither can be combined with another address on the same port.
	//     The port must be 1024 or higher, because the server runs without privileges.
	//   schema:
	//     type: array
	//     minItems: 1
	//     items:
	//       type: string
	MetricsListenAddresses []meta.AddrPort `yaml:"listenAddresses" merge:"replace"`
	//   description: |
	//     The subnets that may connect, at least one.
	//
	//     The node closes connections from other addresses without an answer.
	//   schema:
	//     type: array
	//     minItems: 1
	//     items:
	//       type: string
	//       pattern: ^[0-9a-fA-F.:]+/\d{1,3}$
	MetricsAllowedSubnets []meta.Prefix `yaml:"allowedSubnets" merge:"replace"`
	//   description: |
	//     Serve the metrics over HTTPS. Without this section the node uses plain HTTP.
	//
	//     The machine CA signs the certificate of the node, and its only name is `metricsd`. Prometheus
	//     needs the certificate of the machine CA in `ca_file`, and `server_name: metricsd`.
	MetricsTLS *NodeMetricsTLSConfig `yaml:"tls,omitempty"`
}

// NodeMetricsTLSConfig describes how the node serves its metrics over HTTPS.
type NodeMetricsTLSConfig struct {
	//   description: |
	//     The CA certificates of the clients, PEM encoded. Only clients with a certificate from one of
	//     them can read the metrics. Without it, clients need no certificate.
	//
	//     Use a separate CA, not the machine CA: a client certificate from the machine CA can also open
	//     the API of the node.
	TLSClientCA string `yaml:"clientCA,omitempty"`
}

// NewNodeMetricsConfigV1Alpha1 creates a new node metrics config document.
func NewNodeMetricsConfigV1Alpha1() *NodeMetricsConfigV1Alpha1 {
	return &NodeMetricsConfigV1Alpha1{
		MetaKind:       NodeMetricsConfigKind,
		MetaAPIVersion: "v1alpha1",
	}
}

func exampleNodeMetricsConfigV1Alpha1() *NodeMetricsConfigV1Alpha1 {
	cfg := NewNodeMetricsConfigV1Alpha1()
	cfg.MetricsListenAddresses = []meta.AddrPort{{AddrPort: netip.MustParseAddrPort("0.0.0.0:9100")}}
	cfg.MetricsAllowedSubnets = []meta.Prefix{{Prefix: netip.MustParsePrefix("10.0.0.0/8")}}

	return cfg
}

// Clone implements config.Document interface.
func (s *NodeMetricsConfigV1Alpha1) Clone() config.Document {
	return s.DeepCopy()
}

// NodeMetricsConfigSignal implements config.NodeMetricsConfig interface.
func (s *NodeMetricsConfigV1Alpha1) NodeMetricsConfigSignal() {}

// ListenAddresses implements config.NodeMetricsConfig interface.
func (s *NodeMetricsConfigV1Alpha1) ListenAddresses() []netip.AddrPort {
	return xslices.Map(s.MetricsListenAddresses, func(address meta.AddrPort) netip.AddrPort { return address.AddrPort })
}

// AllowedSubnets implements config.NodeMetricsConfig interface.
func (s *NodeMetricsConfigV1Alpha1) AllowedSubnets() []netip.Prefix {
	return xslices.Map(s.MetricsAllowedSubnets, func(subnet meta.Prefix) netip.Prefix { return subnet.Prefix })
}

// TLSEnabled implements config.NodeMetricsConfig interface.
func (s *NodeMetricsConfigV1Alpha1) TLSEnabled() bool {
	return s.MetricsTLS != nil
}

// ClientCA implements config.NodeMetricsConfig interface.
func (s *NodeMetricsConfigV1Alpha1) ClientCA() string {
	if s.MetricsTLS == nil {
		return ""
	}

	return s.MetricsTLS.TLSClientCA
}

// Validate implements config.Validator interface.
func (s *NodeMetricsConfigV1Alpha1) Validate(validation.RuntimeMode, ...validation.Option) ([]string, error) {
	warnings, err := s.validateAllowedSubnets()

	return warnings, errors.Join(s.validateListenAddresses(), err, s.validateClientCA())
}

func (s *NodeMetricsConfigV1Alpha1) validateListenAddresses() error {
	if len(s.MetricsListenAddresses) == 0 {
		return errors.New("listenAddresses: add at least one address with a port, such as 0.0.0.0:9100")
	}

	var errs []error

	addresses := s.ListenAddresses()

	for i, address := range addresses {
		switch {
		case !address.IsValid() || address.Port() == 0:
			errs = append(errs, fmt.Errorf("listenAddresses: %q needs an address and a port, such as 0.0.0.0:9100", address))
		case address.Port() < firstUnprivilegedPort:
			errs = append(errs, fmt.Errorf("listenAddresses: the port of %s must be %d or higher, because the server runs without privileges", address, firstUnprivilegedPort))
		default:
			errs = append(errs, validateNoOverlap(address, addresses[:i]))
		}
	}

	return errors.Join(errs...)
}

// validateNoOverlap checks that the server can listen on the address after it listens on the others.
func validateNoOverlap(address netip.AddrPort, others []netip.AddrPort) error {
	for _, other := range others {
		if other.Port() != address.Port() {
			continue
		}

		if other.Addr().Unmap() == address.Addr().Unmap() {
			return fmt.Errorf("listenAddresses: %s is listed twice", address)
		}

		// an unspecified address stands for all addresses of both IP versions, whether it is 0.0.0.0 or [::]
		if other.Addr().Unmap().IsUnspecified() || address.Addr().Unmap().IsUnspecified() {
			return fmt.Errorf("listenAddresses: %s and %s overlap, [::]:%d alone serves all IPv4 and IPv6 addresses", other, address, address.Port())
		}
	}

	return nil
}

func (s *NodeMetricsConfigV1Alpha1) validateAllowedSubnets() ([]string, error) {
	if len(s.MetricsAllowedSubnets) == 0 {
		return nil, errors.New("allowedSubnets: add at least one subnet, such as 10.0.0.0/8")
	}

	var (
		warnings []string
		errs     []error
	)

	for _, subnet := range s.AllowedSubnets() {
		switch {
		case !subnet.IsValid():
			errs = append(errs, errors.New("allowedSubnets: a subnet is empty"))
		case subnet.Addr().Is4In6():
			errs = append(errs, fmt.Errorf("allowedSubnets: write %s as an IPv4 subnet", subnet))
		case subnet != subnet.Masked():
			errs = append(errs, fmt.Errorf("allowedSubnets: %s has bits set after the prefix, use %s", subnet, subnet.Masked()))
		case subnet.Bits() == 0:
			warnings = append(warnings, fmt.Sprintf("allowedSubnets: %s lets every address read the metrics of the node", subnet))
		}
	}

	return warnings, errors.Join(errs...)
}

func (s *NodeMetricsConfigV1Alpha1) validateClientCA() error {
	if s.ClientCA() == "" {
		return nil
	}

	if err := meta.AssertValidPEM([]byte(s.ClientCA()), meta.PEMTypeCertificate); err != nil {
		return fmt.Errorf("tls.clientCA: %w", err)
	}

	for block, rest := pem.Decode([]byte(s.ClientCA())); block != nil; block, rest = pem.Decode(rest) {
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return fmt.Errorf("tls.clientCA: %w", err)
		}

		if !cert.IsCA {
			return fmt.Errorf("tls.clientCA: %q is not a CA certificate", cert.Subject)
		}
	}

	return nil
}
