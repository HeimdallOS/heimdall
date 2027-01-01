// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

//go:build integration_api

package api

import (
	"context"
	"time"

	corev1 "k8s.io/api/core/v1"

	"github.com/siderolabs/talos/internal/integration/base"
	"github.com/siderolabs/talos/pkg/machinery/config/machine"
)

// TestVolumeChain changes who shares a volume with whom while the pods run. Two pods have a volume each and
// nothing in common. Then a third pod mounts both volumes.
//
// The CRI gives all volumes of a pod the level of the pod, and a running pod keeps its level. So the third
// pod takes the volumes away from the first two, unless all three had the same level from the start.
func (suite *SELinuxSuite) TestVolumeChain() {
	if suite.Cluster == nil || suite.Cluster.Provisioner() != base.ProvisionerQEMU {
		suite.T().Skip("skipping, the test formats disks")
	}

	suite.labelingNode(true)

	nodeIP := suite.RandomDiscoveredNodeInternalIP(machine.TypeWorker)

	node, err := suite.GetK8sNodeByInternalIP(suite.ctx, nodeIP)
	suite.Require().NoError(err)

	disks := suite.UserDisks(suite.ctx, nodeIP)
	if len(disks) < 2 {
		suite.T().Skipf("skipping, the test needs 2 free disks and %s has %d", node.Name, len(disks))
	}

	for _, test := range []struct {
		name string
		// one, two and both are the levels of the pods with these volumes, empty for what the CRI picks
		one, two, both string
		// shared tells whether the first two pods keep their volumes when the third one starts
		shared bool
	}{
		{name: "random"},
		{name: "per-volume", one: "s0:c701", two: "s0:c702", both: "s0:c701,c702"},
		{name: "per-namespace", one: "s0:c701,c702", two: "s0:c701,c702", both: "s0:c701,c702", shared: true},
	} {
		suite.Run(test.name, func() {
			var claims [2]string

			for i, letter := range []string{"a", "b"} {
				suite.formatDisk(nodeIP, disks[i])
				claims[i] = suite.claimDisk("chain-"+test.name+"-"+letter, node.Name, disks[i])
			}

			start := func(name, level string, privileged bool, volumes ...int) podRunner {
				newPod := suite.NewPod
				if privileged {
					newPod = suite.NewPrivilegedPod
				}

				pod, err := newPod("chain-" + name)
				suite.Require().NoError(err)

				pod = pod.WithNamespace(volumeTestNamespace).WithNodeName(node.Name)

				if level != "" {
					pod = pod.WithSELinuxOptions(&corev1.SELinuxOptions{Level: level})
				}

				for _, i := range volumes {
					pod = pod.WithPersistentVolumeClaim(claims[i], []string{"/one", "/two"}[i])
				}

				// a pod that does not start would keep the disks mounted
				suite.T().Cleanup(func() { pod.Delete(context.Background()) }) //nolint:errcheck

				suite.Require().NoError(pod.Create(suite.ctx, 2*time.Minute), "%s does not start", name)

				return pod
			}

			check := func(when string, pod podRunner, path string, want bool) {
				stdout, stderr, err := pod.Exec(suite.ctx, "tr -d '\\0' </proc/self/attr/current; echo; echo ok >> "+path+"/log")
				suite.T().Logf("%s: %s writes to %s: %v\n%s%s", when, pod.Name(), path, err == nil, stdout, stderr)
				suite.Assert().Equal(want, err == nil, "%s: %s on %s", when, pod.Name(), path)
			}

			first := start("first", test.one, false, 0)
			second := start("second", test.two, false, 1)

			check("nothing in common", first, "/one", true)
			check("nothing in common", second, "/two", true)

			third := start("third", test.both, false, 0, 1)

			check("a third pod has joined", third, "/one", true)
			check("a third pod has joined", third, "/two", true)
			check("a third pod has joined", first, "/one", test.shared)
			check("a third pod has joined", second, "/two", test.shared)

			if !test.shared {
				return
			}

			// the pods at the ends and in the middle are replaced while the others run
			suite.Require().NoError(first.Delete(suite.ctx))

			fourth := start("fourth", test.one, false, 0)

			check("the first pod was replaced", fourth, "/one", true)
			check("the first pod was replaced", third, "/one", true)

			suite.Require().NoError(third.Delete(suite.ctx))

			fifth := start("fifth", test.both, false, 0, 1)

			check("the pod in the middle was replaced", fifth, "/one", true)
			check("the pod in the middle was replaced", fourth, "/one", true)
			check("the pod in the middle was replaced", second, "/two", true)

			// containerd gives the volumes of a privileged pod a label as well, although the pod itself has none
			privileged := start("privileged", test.both, true, 0, 1)

			check("a privileged pod with the level has joined", privileged, "/one", true)
			check("a privileged pod with the level has joined", privileged, "/two", true)
			check("a privileged pod with the level has joined", fourth, "/one", true)
			check("a privileged pod with the level has joined", second, "/two", true)
			check("a privileged pod with the level has joined", fifth, "/two", true)

			random := start("privileged-random", "", true, 0, 1)

			check("a privileged pod without a level has joined", random, "/one", true)
			check("a privileged pod without a level has joined", fourth, "/one", false)
			check("a privileged pod without a level has joined", second, "/two", false)
		})
	}
}
