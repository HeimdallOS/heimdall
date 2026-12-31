// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package runtime_test

import (
	"context"
	"errors"
	"net/netip"
	"sync"
	"testing"
	"time"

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

	services *fakeMetricsdServices
}

func (suite *NodeMetricsSuite) assertRunning(subnet string, starts int) {
	suite.AssertWithin(5*time.Second, 50*time.Millisecond, func() error {
		if actualSubnet, actualStarts := suite.services.state(); actualSubnet != subnet || actualStarts != starts {
			return retry.ExpectedErrorf("metricsd allows %q after %d starts, expected %q after %d", actualSubnet, actualStarts, subnet, starts)
		}

		return nil
	})
}

func machineConfigWithMetrics(subnet string, others ...configconfig.Document) *config.MachineConfig {
	doc := runtimecfg.NewNodeMetricsConfigV1Alpha1()
	doc.MetricsListenAddresses = []meta.AddrPort{{AddrPort: netip.MustParseAddrPort("0.0.0.0:9100")}}
	doc.MetricsAllowedSubnets = []meta.Prefix{{Prefix: netip.MustParsePrefix(subnet)}}

	return config.NewMachineConfig(must(container.New(append(others, doc)...)))
}

func (suite *NodeMetricsSuite) TestReconcile() {
	suite.Create(machineConfigWithMetrics("10.0.0.0/8"))
	suite.assertRunning("10.0.0.0/8", 1)

	replace := func(cfg *config.MachineConfig) {
		current, err := suite.State().Get(suite.Ctx(), cfg.Metadata())
		suite.Require().NoError(err)

		cfg.Metadata().SetVersion(current.Metadata().Version())
		suite.Update(cfg)
	}

	// new settings restart it
	replace(machineConfigWithMetrics("192.0.2.0/24"))
	suite.assertRunning("192.0.2.0/24", 2)

	// an unrelated change does not
	replace(machineConfigWithMetrics("192.0.2.0/24", runtimecfg.NewShutdownConfigV1Alpha1()))

	time.Sleep(300 * time.Millisecond)
	suite.assertRunning("192.0.2.0/24", 2)

	// without the document it does not run
	replace(config.NewMachineConfig(must(container.New(runtimecfg.NewShutdownConfigV1Alpha1()))))
	suite.assertRunning("", 2)
}

func TestNodeMetricsSuite(t *testing.T) {
	t.Parallel()

	s := &NodeMetricsSuite{}

	s.DefaultSuite = ctest.DefaultSuite{
		Timeout: 10 * time.Second,
		AfterSetup: func(suite *ctest.DefaultSuite) {
			s.services = &fakeMetricsdServices{}

			suite.Require().NoError(suite.Runtime().RegisterController(&runtimectrl.NodeMetricsController{V1Alpha1Services: s.services}))
		},
	}

	suite.Run(t, s)
}
