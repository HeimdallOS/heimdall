// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package runtime_test

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/siderolabs/crypto/x509"
	"github.com/siderolabs/go-retry/retry"
	"github.com/stretchr/testify/suite"

	"github.com/siderolabs/talos/internal/app/machined/pkg/controllers/ctest"
	runtimectrl "github.com/siderolabs/talos/internal/app/machined/pkg/controllers/runtime"
	"github.com/siderolabs/talos/internal/app/machined/pkg/system"
	"github.com/siderolabs/talos/internal/app/machined/pkg/system/services"
	configconfig "github.com/siderolabs/talos/pkg/machinery/config/config"
	"github.com/siderolabs/talos/pkg/machinery/config/container"
	"github.com/siderolabs/talos/pkg/machinery/config/types/meta"
	runtimecfg "github.com/siderolabs/talos/pkg/machinery/config/types/runtime"
	"github.com/siderolabs/talos/pkg/machinery/constants"
	"github.com/siderolabs/talos/pkg/machinery/resources/config"
	"github.com/siderolabs/talos/pkg/machinery/resources/secrets"
)

// fakeMetricsdServices records what the controller does with the metricsd service.
type fakeMetricsdServices struct {
	mu     sync.Mutex
	loaded *services.Metricsd
	starts int
}

func (f *fakeMetricsdServices) IsRunning(id string) (system.Service, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.loaded == nil || id != constants.MetricsdServiceID {
		return nil, false, errors.New("not defined")
	}

	return f.loaded, true, nil
}

func (f *fakeMetricsdServices) Load(svcs ...system.Service) []string {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.loaded == nil { // the real one keeps a service that is loaded already
		f.loaded = svcs[0].(*services.Metricsd) //nolint:forcetypeassert
	}

	return []string{constants.MetricsdServiceID}
}

func (f *fakeMetricsdServices) Start(...string) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.starts++

	return nil
}

func (f *fakeMetricsdServices) Unload(context.Context, ...string) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.loaded = nil

	return nil
}

// state returns the first allowed subnet of the loaded service and the number of starts.
func (f *fakeMetricsdServices) state() (string, int) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.loaded == nil {
		return "", f.starts
	}

	return f.loaded.AllowedSubnets[0].String(), f.starts
}

type NodeMetricsSuite struct {
	ctest.DefaultSuite

	services    *fakeMetricsdServices
	runtimePath string
}

func (suite *NodeMetricsSuite) assertRunning(subnet string, starts int) {
	suite.AssertWithin(5*time.Second, 50*time.Millisecond, func() error {
		if actualSubnet, actualStarts := suite.services.state(); actualSubnet != subnet || actualStarts != starts {
			return retry.ExpectedErrorf("metricsd allows %q after %d starts, expected %q after %d", actualSubnet, actualStarts, subnet, starts)
		}

		return nil
	})
}

func nodeMetricsDocument(subnet string) *runtimecfg.NodeMetricsConfigV1Alpha1 {
	doc := runtimecfg.NewNodeMetricsConfigV1Alpha1()
	doc.MetricsListenAddresses = []meta.AddrPort{{AddrPort: netip.MustParseAddrPort("0.0.0.0:9100")}}
	doc.MetricsAllowedSubnets = []meta.Prefix{{Prefix: netip.MustParsePrefix(subnet)}}

	return doc
}

func machineConfigWithMetrics(subnet string, others ...configconfig.Document) *config.MachineConfig {
	return config.NewMachineConfig(must(container.New(append(others, nodeMetricsDocument(subnet))...)))
}

func (suite *NodeMetricsSuite) TestReconcile() {
	suite.Create(machineConfigWithMetrics("10.0.0.0/8"))
	suite.assertRunning("10.0.0.0/8", 1)

	// new settings restart it
	suite.replaceConfig(machineConfigWithMetrics("192.0.2.0/24"))
	suite.assertRunning("192.0.2.0/24", 2)

	// an unrelated change does not
	suite.replaceConfig(machineConfigWithMetrics("192.0.2.0/24", runtimecfg.NewShutdownConfigV1Alpha1()))

	time.Sleep(300 * time.Millisecond)
	suite.assertRunning("192.0.2.0/24", 2)

	// without the document it does not run
	suite.replaceConfig(config.NewMachineConfig(must(container.New(runtimecfg.NewShutdownConfigV1Alpha1()))))
	suite.assertRunning("", 2)
}

func (suite *NodeMetricsSuite) replaceConfig(cfg *config.MachineConfig) {
	current, err := suite.State().Get(suite.Ctx(), cfg.Metadata())
	suite.Require().NoError(err)

	cfg.Metadata().SetVersion(current.Metadata().Version())
	suite.Update(cfg)
}

func (suite *NodeMetricsSuite) assertFiles(expected map[string]string) {
	suite.AssertWithin(5*time.Second, 50*time.Millisecond, func() error {
		for name, contents := range expected {
			data, err := os.ReadFile(filepath.Join(suite.runtimePath, name))
			if err != nil {
				return retry.ExpectedError(err)
			}

			if string(data) != contents {
				return retry.ExpectedErrorf("%s holds %q, expected %q", name, data, contents)
			}
		}

		return nil
	})
}

func (suite *NodeMetricsSuite) TestTLS() {
	const subnet = "10.0.0.0/8"

	withTLS := func(clientCA string) *config.MachineConfig {
		doc := nodeMetricsDocument(subnet)
		doc.MetricsTLS = &runtimecfg.NodeMetricsTLSConfig{TLSClientCA: clientCA}

		return config.NewMachineConfig(must(container.New(doc)))
	}

	suite.Create(machineConfigWithMetrics(subnet))
	suite.assertRunning(subnet, 1)

	// plain HTTP stops at once, although there is no certificate yet
	suite.replaceConfig(withTLS(""))
	suite.assertRunning("", 1)

	certs := secrets.NewNodeMetrics()
	certs.TypedSpec().Server = &x509.PEMEncodedCertificateAndKey{Crt: []byte("crt-1"), Key: []byte("key-1")}
	suite.Create(certs)

	suite.assertRunning(subnet, 2)
	suite.assertFiles(map[string]string{constants.MetricsdCertFilename: "crt-1", constants.MetricsdKeyFilename: "key-1"})

	// a renewed certificate does not restart it
	certs.TypedSpec().Server = &x509.PEMEncodedCertificateAndKey{Crt: []byte("crt-2"), Key: []byte("key-2")}
	suite.Update(certs)

	suite.assertFiles(map[string]string{constants.MetricsdCertFilename: "crt-2", constants.MetricsdKeyFilename: "key-2"})
	suite.assertRunning(subnet, 2)

	// a client CA does
	suite.replaceConfig(withTLS("client-ca"))
	suite.assertRunning(subnet, 3)
	suite.assertFiles(map[string]string{constants.MetricsdClientCAFilename: "client-ca"})

	// without TLS the key does not stay on the node
	suite.replaceConfig(machineConfigWithMetrics(subnet))
	suite.assertRunning(subnet, 4)
	suite.Assert().NoDirExists(suite.runtimePath)
}

func TestNodeMetricsSuite(t *testing.T) {
	t.Parallel()

	s := &NodeMetricsSuite{}

	s.DefaultSuite = ctest.DefaultSuite{
		Timeout: 10 * time.Second,
		AfterSetup: func(suite *ctest.DefaultSuite) {
			s.services = &fakeMetricsdServices{}
			s.runtimePath = filepath.Join(suite.T().TempDir(), "metricsd")

			suite.Require().NoError(suite.Runtime().RegisterController(&runtimectrl.NodeMetricsController{
				V1Alpha1Services: s.services,
				RuntimePath:      s.runtimePath,
				FileOwner:        new(-1),
			}))
		},
	}

	suite.Run(t, s)
}
