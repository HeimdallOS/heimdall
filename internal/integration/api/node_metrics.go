// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

//go:build integration_api

package api

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"syscall"
	"time"

	"github.com/cosi-project/runtime/pkg/safe"
	"github.com/hashicorp/go-cleanhttp"
	dto "github.com/prometheus/client_model/go"
	"github.com/prometheus/common/expfmt"
	"github.com/prometheus/common/model"
	"github.com/siderolabs/go-procfs/procfs"
	"github.com/stretchr/testify/assert"

	"github.com/siderolabs/talos/internal/integration/base"
	"github.com/siderolabs/talos/internal/pkg/selinux/selabel"
	"github.com/siderolabs/talos/pkg/machinery/client"
	"github.com/siderolabs/talos/pkg/machinery/config/types/meta"
	runtimecfg "github.com/siderolabs/talos/pkg/machinery/config/types/runtime"
	"github.com/siderolabs/talos/pkg/machinery/constants"
	"github.com/siderolabs/talos/pkg/machinery/resources/network"
)

const (
	nodeMetricsPort    = 9100
	nodeMetricsTimeout = 30 * time.Second
)

// NodeMetricsSuite verifies that a node serves its operating system metrics when it is told to.
type NodeMetricsSuite struct {
	base.APISuite

	ctx       context.Context //nolint:containedctx
	ctxCancel context.CancelFunc
}

// SuiteName returns the name of the suite.
func (suite *NodeMetricsSuite) SuiteName() string {
	return "api.NodeMetricsSuite"
}

// SetupTest prepares the context of a test.
func (suite *NodeMetricsSuite) SetupTest() {
	suite.ctx, suite.ctxCancel = context.WithTimeout(context.Background(), 5*time.Minute)
}

// TearDownTest cancels the context of a test.
func (suite *NodeMetricsSuite) TearDownTest() {
	if suite.ctxCancel != nil {
		suite.ctxCancel()
	}
}

// TestServe adds the document, takes the access away and removes the document again.
func (suite *NodeMetricsSuite) TestServe() {
	node := suite.RandomDiscoveredNodeInternalIP()
	nodeCtx := client.WithNode(suite.ctx, node)

	if _, err := safe.StateGetByID[*network.NfTablesChain](nodeCtx, suite.Client.State(), "ingress"); err == nil {
		suite.T().Skip("the firewall of the node blocks the port")
	}

	address, err := netip.ParseAddr(node)
	suite.Require().NoError(err)

	everyone, nobody := netip.PrefixFrom(netip.IPv4Unspecified(), 0), netip.MustParsePrefix("192.0.2.0/24")
	if address.Is6() {
		everyone, nobody = netip.PrefixFrom(netip.IPv6Unspecified(), 0), netip.MustParsePrefix("2001:db8::/32")
	}

	target := netip.AddrPortFrom(address, nodeMetricsPort)

	suite.T().Logf("testing the metrics of node %s", node)
	suite.Require().ErrorIs(suite.connect(target), syscall.ECONNREFUSED, "the port is open without the document")

	doc := runtimecfg.NewNodeMetricsConfigV1Alpha1()
	doc.MetricsListenAddresses = []meta.AddrPort{{AddrPort: netip.AddrPortFrom(everyone.Addr(), nodeMetricsPort)}}
	doc.MetricsAllowedSubnets = []meta.Prefix{{Prefix: everyone}}

	suite.PatchMachineConfig(nodeCtx, doc)

	defer suite.RemoveMachineConfigDocuments(nodeCtx, runtimecfg.NodeMetricsConfigKind)

	var metrics map[string]*dto.MetricFamily

	suite.Require().Eventually(func() bool {
		metrics, err = suite.scrape(target)

		return err == nil
	}, nodeMetricsTimeout, time.Second, "the node does not serve metrics")

	suite.assertMetrics(nodeCtx, metrics)
	suite.assertProcess(nodeCtx)

	doc.MetricsAllowedSubnets = []meta.Prefix{{Prefix: nobody}}
	suite.PatchMachineConfig(nodeCtx, doc)

	suite.Require().Eventually(func() bool {
		// it listens, but does not answer
		if suite.connect(target) != nil {
			return false
		}

		_, err = suite.scrape(target)

		return err != nil
	}, nodeMetricsTimeout, time.Second, "the node still serves metrics to other subnets")

	suite.RemoveMachineConfigDocuments(nodeCtx, runtimecfg.NodeMetricsConfigKind)

	suite.Require().EventuallyWithT(func(collect *assert.CollectT) {
		assert.ErrorIs(collect, suite.connect(target), syscall.ECONNREFUSED)
	}, nodeMetricsTimeout, time.Second, "the port is still open")
}

func (suite *NodeMetricsSuite) connect(target netip.AddrPort) error {
	ctx, cancel := context.WithTimeout(suite.ctx, 5*time.Second)
	defer cancel()

	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", target.String())
	if err != nil {
		return fmt.Errorf("connecting to %s: %w", target, err)
	}

	return conn.Close() //nolint:wrapcheck
}

func (suite *NodeMetricsSuite) scrape(target netip.AddrPort) (map[string]*dto.MetricFamily, error) {
	ctx, cancel := context.WithTimeout(suite.ctx, 15*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+target.String()+"/metrics", http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("creating the request: %w", err)
	}

	resp, err := cleanhttp.DefaultClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("scraping %s: %w", target, err)
	}

	defer resp.Body.Close() //nolint:errcheck

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("scraping %s: status %s", target, resp.Status)
	}

	parser := expfmt.NewTextParser(model.UTF8Validation)

	metrics, err := parser.TextToMetricFamilies(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("parsing the metrics of %s: %w", target, err)
	}

	return metrics, nil
}

func (suite *NodeMetricsSuite) assertMetrics(nodeCtx context.Context, metrics map[string]*dto.MetricFamily) {
	for _, name := range []string{
		"node_boot_time_seconds",
		"node_cpu_seconds_total",
		"node_disk_read_bytes_total",
		"node_filesystem_avail_bytes",
		"node_load1",
		"node_memory_MemAvailable_bytes",
		"node_network_receive_bytes_total",
		"node_pressure_memory_waiting_seconds_total",
		"node_systemd_unit_state",
		"node_timex_sync_status",
		"node_uname_info",
	} {
		suite.Assert().Contains(metrics, name)
	}

	for _, metric := range metrics["node_scrape_collector_success"].GetMetric() {
		suite.Assert().EqualValues(1, metric.GetGauge().GetValue(), "%s", metric.GetLabel())
	}

	suite.Require().Contains(metrics, "node_memory_MemTotal_bytes")
	suite.Assert().EqualValues(suite.ReadMemTotal(nodeCtx), metrics["node_memory_MemTotal_bytes"].GetMetric()[0].GetGauge().GetValue())

	mountpoints := map[string]struct{}{}

	for _, metric := range metrics["node_filesystem_size_bytes"].GetMetric() {
		for _, label := range metric.GetLabel() {
			if label.GetName() == "mountpoint" {
				mountpoints[label.GetValue()] = struct{}{}
			}
		}
	}

	suite.Assert().Contains(mountpoints, constants.EphemeralMountPoint)
}

// assertProcess checks that metricsd can do no more than it needs to.
func (suite *NodeMetricsSuite) assertProcess(nodeCtx context.Context) {
	resp, err := suite.Client.Processes(nodeCtx)
	suite.Require().NoError(err)

	found := false

	for _, msg := range resp.GetMessages() {
		for _, process := range msg.GetProcesses() {
			if process.GetCommand() != constants.MetricsdServiceID {
				continue
			}

			found = true
			proc := fmt.Sprintf("/proc/%d/", process.GetPid())

			status := suite.ReadFile(nodeCtx, proc+"status")
			suite.Assert().Contains(status, "CapPrm:\t0000000000000000\nCapEff:\t0000000000000000\nCapBnd:\t0000000000000000")
			suite.Assert().Contains(status, "Uid:\t57\t57\t57\t57\nGid:\t56\t56\t56\t56")
			suite.Assert().Regexp(`(?m)^Groups:\s*$`, status)

			suite.Assert().Contains(suite.ReadFile(nodeCtx, proc+"cgroup"), "0::/"+constants.CgroupMetricsd)
			suite.Assert().Contains(suite.ReadFile(nodeCtx, proc+"environ"), constants.EnvMetricsdGomemlimit())

			if procfs.NewCmdline(suite.ReadCmdline(nodeCtx)).Get(constants.KernelParamSELinux).First() != nil {
				suite.Assert().Contains(suite.ReadFile(nodeCtx, proc+"attr/current"), selabel.Metricsd())
			}
		}
	}

	suite.Assert().True(found, "metricsd does not run as a process of its own")
}

func init() {
	allSuites = append(allSuites, new(NodeMetricsSuite))
}
