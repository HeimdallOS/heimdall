// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package secrets_test

import (
	stdlibx509 "crypto/x509"
	"fmt"
	"net/url"
	"testing"
	"time"

	"github.com/cosi-project/runtime/pkg/safe"
	"github.com/siderolabs/crypto/x509"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/suite"

	"github.com/siderolabs/talos/internal/app/machined/pkg/controllers/ctest"
	secretsctrl "github.com/siderolabs/talos/internal/app/machined/pkg/controllers/secrets"
	"github.com/siderolabs/talos/internal/pkg/certtime"
	"github.com/siderolabs/talos/pkg/machinery/config/machine"
	"github.com/siderolabs/talos/pkg/machinery/resources/config"
	"github.com/siderolabs/talos/pkg/machinery/resources/secrets"
)

func TestDiscoveryServiceSuite(t *testing.T) {
	t.Parallel()

	suite.Run(t, &DiscoveryServiceSuite{
		DefaultSuite: ctest.DefaultSuite{
			Timeout: 10 * time.Second,
			AfterSetup: func(suite *ctest.DefaultSuite) {
				suite.Require().NoError(suite.Runtime().RegisterController(&secretsctrl.DiscoveryServiceController{}))
			},
		},
	})
}

type DiscoveryServiceSuite struct {
	ctest.DefaultSuite
}

// setup creates the inputs of the controller for a node of the given type and returns the machine CA.
func (suite *DiscoveryServiceSuite) setup(machineType machine.Type, endpoint string) *x509.CertificateAuthority {
	ca, err := x509.NewSelfSignedCertificateAuthority(x509.Organization("heimdall"))
	suite.Require().NoError(err)

	osRoot := secrets.NewOSRoot(secrets.OSRootID)
	osRoot.TypedSpec().IssuingCA = &x509.PEMEncodedCertificateAndKey{Crt: ca.CrtPEM, Key: ca.KeyPEM}
	osRoot.TypedSpec().AcceptedCAs = []*x509.PEMEncodedCertificate{{Crt: ca.CrtPEM}}
	suite.Create(osRoot)

	machineTypeRes := config.NewMachineType()
	machineTypeRes.SetMachineType(machineType)
	suite.Create(machineTypeRes)

	certSANs := secrets.NewCertSAN(secrets.NamespaceName, secrets.CertSANAPIID)
	certSANs.TypedSpec().Append("cp-1", "cp-1.example.com", "10.5.0.2", "127.0.0.1")
	certSANs.TypedSpec().FQDN = "cp-1.example.com"
	suite.Create(certSANs)

	endpointURL, err := url.Parse(endpoint)
	suite.Require().NoError(err)

	k8sRoot := secrets.NewKubernetesRoot(secrets.KubernetesRootID)
	k8sRoot.TypedSpec().Endpoint = endpointURL
	suite.Create(k8sRoot)

	return ca
}

func (suite *DiscoveryServiceSuite) TestControlPlaneWithIPEndpoint() {
	ca := suite.setup(machine.TypeControlPlane, "https://10.5.0.50:6443")

	ctest.AssertResource(suite, secrets.DiscoveryServiceID,
		func(res *secrets.DiscoveryService, asrt *assert.Assertions) {
			spec := res.TypedSpec()

			asrt.Equal([]*x509.PEMEncodedCertificate{{Crt: ca.CrtPEM}}, spec.AcceptedCAs)

			if !asrt.NotNil(spec.Server) {
				return
			}

			cert, err := spec.Server.GetCert()
			if !asrt.NoError(err) {
				return
			}

			asrt.WithinDuration(time.Now().Add(-certtime.ClockSkew), cert.NotBefore, time.Minute)

			// The host of the cluster endpoint is added to the names of the node.
			asrt.Equal("[10.5.0.2 10.5.0.50 127.0.0.1]", fmt.Sprintf("%v", cert.IPAddresses))
			asrt.Equal([]string{"cp-1", "cp-1.example.com"}, cert.DNSNames)
			asrt.Equal("cp-1.example.com", cert.Subject.CommonName)
			asrt.Equal([]stdlibx509.ExtKeyUsage{stdlibx509.ExtKeyUsageServerAuth}, cert.ExtKeyUsage)

			// A node verifies the certificate with the machine CA and nothing else.
			roots := stdlibx509.NewCertPool()
			asrt.True(roots.AppendCertsFromPEM(ca.CrtPEM))

			_, err = cert.Verify(stdlibx509.VerifyOptions{
				Roots:     roots,
				DNSName:   "10.5.0.50",
				KeyUsages: []stdlibx509.ExtKeyUsage{stdlibx509.ExtKeyUsageServerAuth},
			})
			asrt.NoError(err)
		})
}

func (suite *DiscoveryServiceSuite) TestControlPlaneWithDNSEndpoint() {
	suite.setup(machine.TypeControlPlane, "https://cluster.example.com:6443")

	ctest.AssertResource(suite, secrets.DiscoveryServiceID,
		func(res *secrets.DiscoveryService, asrt *assert.Assertions) {
			if !asrt.NotNil(res.TypedSpec().Server) {
				return
			}

			cert, err := res.TypedSpec().Server.GetCert()
			if !asrt.NoError(err) {
				return
			}

			asrt.WithinDuration(time.Now().Add(-certtime.ClockSkew), cert.NotBefore, time.Minute)

			asrt.Equal([]string{"cluster.example.com", "cp-1", "cp-1.example.com"}, cert.DNSNames)
		})
}

func (suite *DiscoveryServiceSuite) TestWorkerGetsNoCertificate() {
	suite.setup(machine.TypeWorker, "https://10.5.0.50:6443")

	// Give the controller time to reconcile, then check that it did not issue anything.
	time.Sleep(500 * time.Millisecond)

	ctest.AssertNoResource[*secrets.DiscoveryService](suite, secrets.DiscoveryServiceID)
}

func (suite *DiscoveryServiceSuite) TestCertificateRemovedWhenNodeBecomesWorker() {
	suite.setup(machine.TypeControlPlane, "https://10.5.0.50:6443")

	ctest.AssertResource(suite, secrets.DiscoveryServiceID,
		func(*secrets.DiscoveryService, *assert.Assertions) {})

	_, err := safe.StateUpdateWithConflicts(suite.Ctx(), suite.State(), config.NewMachineType().Metadata(),
		func(res *config.MachineType) error {
			res.SetMachineType(machine.TypeWorker)

			return nil
		})
	suite.Require().NoError(err)

	ctest.AssertNoResource[*secrets.DiscoveryService](suite, secrets.DiscoveryServiceID)
}

func (suite *DiscoveryServiceSuite) TestCertificateRemovedWhenMachineCAKeyIsGone() {
	suite.setup(machine.TypeControlPlane, "https://10.5.0.50:6443")

	ctest.AssertResource(suite, secrets.DiscoveryServiceID,
		func(*secrets.DiscoveryService, *assert.Assertions) {})

	_, err := safe.StateUpdateWithConflicts(suite.Ctx(), suite.State(), secrets.NewOSRoot(secrets.OSRootID).Metadata(),
		func(res *secrets.OSRoot) error {
			res.TypedSpec().IssuingCA = nil

			return nil
		})
	suite.Require().NoError(err)

	ctest.AssertNoResource[*secrets.DiscoveryService](suite, secrets.DiscoveryServiceID)
}

func (suite *DiscoveryServiceSuite) TestCertificateRemovedWhenMachineCAIsDestroyed() {
	suite.setup(machine.TypeControlPlane, "https://10.5.0.50:6443")

	ctest.AssertResource(suite, secrets.DiscoveryServiceID,
		func(*secrets.DiscoveryService, *assert.Assertions) {})

	suite.Destroy(secrets.NewOSRoot(secrets.OSRootID))

	ctest.AssertNoResource[*secrets.DiscoveryService](suite, secrets.DiscoveryServiceID)
}

func (suite *DiscoveryServiceSuite) TestCertificateWaitsForMissingClusterEndpoint() {
	ca := suite.setup(machine.TypeControlPlane, "https://10.5.0.50:6443")

	ctest.AssertResource(suite, secrets.DiscoveryServiceID,
		func(*secrets.DiscoveryService, *assert.Assertions) {})

	suite.Destroy(secrets.NewKubernetesRoot(secrets.KubernetesRootID))

	// While the cluster endpoint is missing, a new accepted CA is not picked up,
	// because the controller waits for its inputs, and the old certificate stays.
	other, err := x509.NewSelfSignedCertificateAuthority(x509.Organization("other"))
	suite.Require().NoError(err)

	accepted := []*x509.PEMEncodedCertificate{{Crt: ca.CrtPEM}, {Crt: other.CrtPEM}}

	_, err = safe.StateUpdateWithConflicts(suite.Ctx(), suite.State(), secrets.NewOSRoot(secrets.OSRootID).Metadata(),
		func(res *secrets.OSRoot) error {
			res.TypedSpec().AcceptedCAs = accepted

			return nil
		})
	suite.Require().NoError(err)

	ctest.AssertResource(suite, secrets.DiscoveryServiceID,
		func(res *secrets.DiscoveryService, asrt *assert.Assertions) {
			asrt.Equal([]*x509.PEMEncodedCertificate{{Crt: ca.CrtPEM}}, res.TypedSpec().AcceptedCAs)
		})

	endpointURL, err := url.Parse("https://10.5.0.50:6443")
	suite.Require().NoError(err)

	k8sRoot := secrets.NewKubernetesRoot(secrets.KubernetesRootID)
	k8sRoot.TypedSpec().Endpoint = endpointURL
	suite.Create(k8sRoot)

	ctest.AssertResource(suite, secrets.DiscoveryServiceID,
		func(res *secrets.DiscoveryService, asrt *assert.Assertions) {
			asrt.Equal(accepted, res.TypedSpec().AcceptedCAs)
		})
}
