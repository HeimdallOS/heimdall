// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

//go:build integration_api && integration_shutdown

package api

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"

	"github.com/siderolabs/talos/internal/integration/base"
	machineapi "github.com/siderolabs/talos/pkg/machinery/api/machine"
	"github.com/siderolabs/talos/pkg/machinery/client"
	"github.com/siderolabs/talos/pkg/machinery/config/machine"
	configruntime "github.com/siderolabs/talos/pkg/machinery/config/types/runtime"
)

// The QEMU provisioner runs a userspace NFS server on the bridge gateway when the cluster is created
// with --with-nfs; see pkg/provision/providers/vm/nfs_linux.go.
const (
	hungNFSExport = "/export"
	hungNFSPort   = 2049
)

// RebootHungMountSuite verifies that a reboot finishes within the shutdown timeout while a volume
// does not respond. The NFS volume is mounted in the host mount namespace, so this suite checks the
// unmount fallbacks; hack/heimdall/reboot-hung-nfs.sh checks the deadline with a pod volume, which the
// release workflow runs on every candidate.
//
// The suite runs only with the integration_shutdown build tag, because it leaves the NFS client of a
// worker stuck until that worker reboots. It needs a QEMU cluster created with --with-nfs, whose NFS
// server runs on the host, and the -talos.nfs flag.
type RebootHungMountSuite struct {
	base.K8sSuite

	ctx       context.Context //nolint:containedctx
	ctxCancel context.CancelFunc
}

// SuiteName ...
func (suite *RebootHungMountSuite) SuiteName() string {
	return "api.RebootHungMountSuite"
}

// SetupTest ...
func (suite *RebootHungMountSuite) SetupTest() {
	if !suite.Capabilities().SupportsReboot {
		suite.T().Skip("cluster doesn't support reboots")
	}

	if !suite.NFS {
		suite.T().Skip("skipping test without the embedded NFS server")
	}

	if suite.Cluster == nil || suite.Cluster.Provisioner() != base.ProvisionerQEMU {
		suite.T().Skip("skipping test for non-qemu provisioner")
	}

	suite.ctx, suite.ctxCancel = context.WithTimeout(context.Background(), 30*time.Minute)

	suite.WaitForBootDone(suite.ctx)
}

// TearDownTest ...
func (suite *RebootHungMountSuite) TearDownTest() {
	if suite.ctxCancel != nil {
		suite.ctxCancel()
	}
}

// TestRebootWithUnreachableNFSServer mounts an export of the NFS server on the host on a worker,
// blocks the NFS port with nftables on the worker while a process writes to the volume, and reboots
// the worker.
//
// Without the shutdown deadline the reboot waits forever for the volume. With it, the worker must
// come back within the shutdown timeout plus the time it takes to boot, and the task events of the
// reboot must name the step which waited for the volume.
func (suite *RebootHungMountSuite) TestRebootWithUnreachableNFSServer() {
	const (
		shutdownTimeout = configruntime.MinShutdownTimeout
		bootAllowance   = 5 * time.Minute
		hostMountPoint  = "/var/hung-nfs"
	)

	node := suite.RandomDiscoveredNodeInternalIP(machine.TypeWorker)
	nodeCtx := client.WithNode(suite.ctx, node)

	shutdownConfig := configruntime.NewShutdownConfigV1Alpha1()
	shutdownConfig.ShutdownTimeout = shutdownTimeout

	suite.PatchMachineConfig(nodeCtx, shutdownConfig)

	suite.T().Cleanup(func() {
		suite.RemoveMachineConfigDocuments(client.WithNode(context.Background(), node), configruntime.ShutdownConfigKind)
	})

	gatewayAddrs := suite.Cluster.Info().Network.GatewayAddrs
	suite.Require().NotEmpty(gatewayAddrs, "QEMU cluster has no gateway address")

	serverIP := gatewayAddrs[0].String()

	k8sNode, err := suite.GetK8sNodeByInternalIP(suite.ctx, node)
	suite.Require().NoError(err)

	// the client pod mounts the volume into the host mount namespace, under /var, as a CSI driver would
	nfsClient, err := suite.NewPrivilegedPod("nfs-client")
	suite.Require().NoError(err)

	nfsClient = nfsClient.
		WithNodeName(k8sNode.Name).
		WithHostVolumeMountPropagation(hostMountPoint, "/mnt/hung", corev1.MountPropagationBidirectional)

	suite.Require().NoError(nfsClient.Create(suite.ctx, 5*time.Minute))

	suite.T().Cleanup(func() {
		suite.Assert().NoError(nfsClient.Delete(context.Background()))
	})

	_, _, err = nfsClient.Exec(suite.ctx, strings.Join([]string{
		"apk add --no-cache nfs-utils nftables",
		fmt.Sprintf("mount -t nfs4 -o vers=4.1,proto=tcp,port=%d,hard,timeo=600 %s:%s /mnt/hung", hungNFSPort, serverIP, hungNFSExport),
		"echo before > /mnt/hung/marker",
	}, " && "))
	suite.Require().NoError(err)

	// block the NFS port of the server in the host network namespace of the worker, then keep writing
	// to the volume, so that the unmount and the sync both wait for a server which never answers.
	// Only the NFS port is dropped: the gateway also runs the registry and is the address the API
	// requests of this test come from. The table lives in memory and is gone after the reboot.
	_, _, err = nfsClient.Exec(suite.ctx, strings.Join([]string{
		"nft add table inet heimdall_hung_nfs",
		"nft add chain inet heimdall_hung_nfs out '{ type filter hook output priority 0; }'",
		fmt.Sprintf("nft add rule inet heimdall_hung_nfs out ip daddr %s tcp dport %d drop", serverIP, hungNFSPort),
		"(dd if=/dev/zero of=/mnt/hung/blocked bs=1M count=64 conv=fsync >/dev/null 2>&1 &)",
	}, " && "))
	suite.Require().NoError(err)

	messages := suite.watchTaskMessages(nodeCtx)

	start := time.Now()

	suite.AssertRebooted(
		suite.ctx, node, func(nodeCtx context.Context) error {
			return base.IgnoreGRPCUnavailable(suite.Client.Reboot(nodeCtx))
		}, shutdownTimeout+bootAllowance,
		suite.CleanupFailedPods,
	)

	elapsed := time.Since(start)

	suite.T().Logf("node %s rebooted in %s with an unreachable NFS server", node, elapsed)

	suite.Assert().Less(elapsed, shutdownTimeout+bootAllowance)

	stuckStep := messages.find(func(message string) bool {
		return strings.Contains(message, hostMountPoint) ||
			(strings.HasPrefix(message, "shutdownDeadline: the reboot sequence did not stop the node") && strings.Contains(message, "task "))
	})
	suite.Assert().NotEmpty(stuckStep, "no task event named the step stuck on the volume; events seen:\n%s", strings.Join(messages.all(), "\n"))

	suite.T().Logf("stuck step reported: %s", stuckStep)
}

// taskMessages collects the messages of the task events of a node.
type taskMessages struct {
	mu       sync.Mutex
	messages []string
}

func (m *taskMessages) add(message string) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.messages = append(m.messages, message)
}

func (m *taskMessages) all() []string {
	m.mu.Lock()
	defer m.mu.Unlock()

	return append([]string(nil), m.messages...)
}

func (m *taskMessages) find(match func(string) bool) string {
	for _, message := range m.all() {
		if match(message) {
			return message
		}
	}

	return ""
}

// watchTaskMessages records the task events with a message until the test ends.
func (suite *RebootHungMountSuite) watchTaskMessages(nodeCtx context.Context) *taskMessages {
	messages := &taskMessages{}

	watchCtx, watchCancel := context.WithCancel(nodeCtx)
	suite.T().Cleanup(watchCancel)

	eventsCh := make(chan client.EventResult)
	suite.Require().NoError(suite.Client.EventsWatchV2(watchCtx, eventsCh))

	go func() {
		for {
			select {
			case <-watchCtx.Done():
				return
			case event := <-eventsCh:
				if task, ok := event.Event.Payload.(*machineapi.TaskEvent); ok && task.GetMessage() != "" {
					messages.add(task.GetTask() + ": " + task.GetMessage())
				}
			}
		}
	}()

	return messages
}

func init() {
	allSuites = append(allSuites, new(RebootHungMountSuite))
}
