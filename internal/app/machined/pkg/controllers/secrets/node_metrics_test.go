// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package secrets_test

import (
	stdlibx509 "crypto/x509"
	"net/netip"
	"testing"
	"time"

	"github.com/siderolabs/crypto/x509"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/suite"

	"github.com/siderolabs/talos/internal/app/machined/pkg/controllers/ctest"
	secretsctrl "github.com/siderolabs/talos/internal/app/machined/pkg/controllers/secrets"
	"github.com/siderolabs/talos/pkg/machinery/config/container"
	"github.com/siderolabs/talos/pkg/machinery/config/types/meta"
	runtimecfg "github.com/siderolabs/talos/pkg/machinery/config/types/runtime"
	"github.com/siderolabs/talos/pkg/machinery/constants"
	"github.com/siderolabs/talos/pkg/machinery/resources/config"
	"github.com/siderolabs/talos/pkg/machinery/resources/secrets"
)

func TestNodeMetricsSuite(t *testing.T) {
	t.Parallel()

	suite.Run(t, &NodeMetricsSuite{
		Timeout: 10 * time.Second,
		AfterSetup: func(suite *ctest.DefaultSuite) {
			suite.Require().NoError(suite.Runtime().RegisterController(&secretsctrl.NodeMetricsController{}))
		},
	})
}

type NodeMetricsSuite struct {
	ctest.DefaultSuite
}

func (suite *NodeMetricsSuite) machineConfig(tls bool) *config.MachineConfig {
	doc := runtimecfg.NewNodeMetricsConfigV1Alpha1()
	doc.MetricsListenAddresses = []meta.AddrPort{{AddrPort: netip.MustParseAddrPort("0.0.0.0:9100")}}
	doc.MetricsAllowedSubnets = []meta.Prefix{{Prefix: netip.MustParsePrefix("10.0.0.0/8")}}

	if tls {
		doc.MetricsTLS = &runtimecfg.NodeMetricsTLSConfig{}
	}

	provider, err := container.New(doc)
	suite.Require().NoError(err)

	return config.NewMachineConfig(provider)
}

func (suite *NodeMetricsSuite) replaceConfig(cfg *config.MachineConfig) {
	current, err := suite.State().Get(suite.Ctx(), cfg.Metadata())
	suite.Require().NoError(err)

	cfg.Metadata().SetVersion(current.Metadata().Version())
	suite.Update(cfg)
}

func (suite *NodeMetricsSuite) newCA() *x509.CertificateAuthority {
	ca, err := x509.NewSelfSignedCertificateAuthority(x509.Organization("heimdall"))
	suite.Require().NoError(err)

	return ca
}

func (suite *NodeMetricsSuite) assertSignedBy(ca *x509.CertificateAuthority) (serial string) {
	ctest.AssertResource(suite, secrets.NodeMetricsID, func(res *secrets.NodeMetrics, asrt *assert.Assertions) {
		cert, err := res.TypedSpec().Server.GetCert()
		if !asrt.NoError(err) {
			return
		}

		serial = cert.SerialNumber.String()

		// an address in it would let a stolen key pose as the machine API
		asrt.Empty(cert.IPAddresses)
		asrt.Equal([]string{constants.MetricsdServerName}, cert.DNSNames)
		asrt.Equal([]stdlibx509.ExtKeyUsage{stdlibx509.ExtKeyUsageServerAuth}, cert.ExtKeyUsage)
		asrt.Empty(cert.Subject.Organization)

		roots := stdlibx509.NewCertPool()
		asrt.True(roots.AppendCertsFromPEM(ca.CrtPEM))

		_, err = cert.Verify(stdlibx509.VerifyOptions{Roots: roots, DNSName: constants.MetricsdServerName})
		asrt.NoError(err)
	})

	return serial
}

func (suite *NodeMetricsSuite) TestControlPlane() {
	first, second := suite.newCA(), suite.newCA()

	osRoot := secrets.NewOSRoot(secrets.OSRootID)
	osRoot.TypedSpec().IssuingCA = &x509.PEMEncodedCertificateAndKey{Crt: first.CrtPEM, Key: first.KeyPEM}
	osRoot.TypedSpec().AcceptedCAs = []*x509.PEMEncodedCertificate{{Crt: first.CrtPEM}}
	suite.Create(osRoot)

	suite.Create(suite.machineConfig(false))

	time.Sleep(300 * time.Millisecond)
	ctest.AssertNoResource[*secrets.NodeMetrics](suite, secrets.NodeMetricsID)

	suite.replaceConfig(suite.machineConfig(true))
	serial := suite.assertSignedBy(first)

	// an unrelated change keeps the certificate
	osRoot.TypedSpec().Token = "token"
	suite.Update(osRoot)

	time.Sleep(300 * time.Millisecond)
	suite.Assert().Equal(serial, suite.assertSignedBy(first))

	// during a rotation both CAs are accepted, and it stays as well
	osRoot.TypedSpec().IssuingCA = &x509.PEMEncodedCertificateAndKey{Crt: second.CrtPEM, Key: second.KeyPEM}
	osRoot.TypedSpec().AcceptedCAs = []*x509.PEMEncodedCertificate{{Crt: first.CrtPEM}, {Crt: second.CrtPEM}}
	suite.Update(osRoot)

	time.Sleep(300 * time.Millisecond)
	suite.Assert().Equal(serial, suite.assertSignedBy(first))

	// when the old CA goes, a new certificate comes
	osRoot.TypedSpec().AcceptedCAs = []*x509.PEMEncodedCertificate{{Crt: second.CrtPEM}}
	suite.Update(osRoot)
	suite.assertSignedBy(second)

	suite.replaceConfig(suite.machineConfig(false))
	ctest.AssertNoResource[*secrets.NodeMetrics](suite, secrets.NodeMetricsID)
}

// TestWorkerWithoutEndpoints checks that a worker waits for the addresses of the control plane.
func (suite *NodeMetricsSuite) TestWorkerWithoutEndpoints() {
	osRoot := secrets.NewOSRoot(secrets.OSRootID)
	osRoot.TypedSpec().AcceptedCAs = []*x509.PEMEncodedCertificate{{Crt: suite.newCA().CrtPEM}}
	suite.Create(osRoot)
	suite.Create(suite.machineConfig(true))

	time.Sleep(300 * time.Millisecond)
	ctest.AssertNoResource[*secrets.NodeMetrics](suite, secrets.NodeMetricsID)
}
