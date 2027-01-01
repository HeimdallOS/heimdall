// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

//go:build integration_api

package api

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/siderolabs/go-retry/retry"
	corev1 "k8s.io/api/core/v1"
	apiresource "k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/siderolabs/talos/internal/integration/base"
	"github.com/siderolabs/talos/pkg/machinery/api/common"
	"github.com/siderolabs/talos/pkg/machinery/api/storage"
	"github.com/siderolabs/talos/pkg/machinery/client"
	"github.com/siderolabs/talos/pkg/machinery/config/machine"
	"github.com/siderolabs/talos/pkg/machinery/constants"
)

const volumeTestNamespace = "kube-system"

// TestSharedVolume checks that two pods on one node can both write to one ReadWriteOnce volume, which has
// just been formatted and has no SELinux labels.
func (suite *SELinuxSuite) TestSharedVolume() {
	nodeIP := suite.RandomDiscoveredNodeInternalIP(machine.TypeWorker)

	node, err := suite.GetK8sNodeByInternalIP(suite.ctx, nodeIP)
	suite.Require().NoError(err)

	if suite.Cluster == nil || suite.Cluster.Provisioner() != base.ProvisionerQEMU {
		suite.T().Skip("skipping, the test formats a disk")
	}

	disks := suite.UserDisks(suite.ctx, nodeIP)

	for i, test := range []struct {
		name    string
		fsGroup int64 // zero when the pods set none
	}{
		{name: "plain"},
		{name: "fsgroup", fsGroup: 2000},
	} {
		suite.Run(test.name, func() {
			if len(disks) <= i {
				suite.T().Skipf("skipping, the test needs %d free disks and %s has %d", i+1, node.Name, len(disks))
			}

			defer suite.logDenials(nodeIP)

			suite.formatDisk(nodeIP, disks[i])

			claim := suite.claimDisk("selinux-shared-"+test.name, node.Name, disks[i])

			newPod := func(name string) podRunner {
				def, err := suite.NewPod(name)
				suite.Require().NoError(err)

				pod := def.WithNamespace(volumeTestNamespace).WithNodeName(node.Name).WithPersistentVolumeClaim(claim, "/data")
				if test.fsGroup != 0 {
					pod = pod.WithFSGroup(test.fsGroup)
				}

				// a pod that does not start would keep the disk mounted
				suite.T().Cleanup(func() { pod.Delete(context.Background()) }) //nolint:errcheck

				suite.Require().NoError(pod.Create(suite.ctx, 2*time.Minute), "%s does not start", name)

				return pod
			}

			write := func(pod podRunner, who string) {
				stdout, stderr, err := pod.Exec(suite.ctx, "tr -d '\\0' < /proc/self/attr/current; echo; ls -la /data; echo ok >> /data/log")
				suite.Assert().NoError(err, "%s cannot write: %s", who, stderr)
				suite.T().Logf("%s:\n%s%s", who, stdout, stderr)
			}

			first := newPod("selinux-first")

			write(first, "the first pod")

			second := newPod("selinux-second")

			write(second, "the second pod")
			write(first, "the first pod, after the second one has started,")
		})
	}
}

// formatDisk creates a filesystem on a disk, as a CSI driver does, and wipes the disk after the test. The
// kubelet cannot do it, because its image has no mkfs.
func (suite *SELinuxSuite) formatDisk(nodeIP, disk string) {
	suite.T().Cleanup(func() {
		// the context of the test may have expired
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()

		// the disk is busy until the kubelet has unmounted it
		suite.Assert().NoError(retry.Constant(2*time.Minute, retry.WithUnits(time.Second)).RetryWithContext(ctx, func(ctx context.Context) error {
			return retry.ExpectedError(suite.Client.BlockDeviceWipe(client.WithNode(ctx, nodeIP), &storage.BlockDeviceWipeRequest{
				Devices: []*storage.BlockDeviceWipeDescriptor{{Device: filepath.Base(disk)}},
			}))
		}), "wiping %s", disk)
	})

	stdout, exitCode := suite.RunDebugContainer(suite.ctx, nodeIP, "mkfs.xfs", disk)
	suite.Require().Zero(exitCode, "mkfs.xfs %s: %s", disk, stdout)
}

// claimDisk returns a bound claim for the filesystem on a whole disk.
func (suite *SELinuxSuite) claimDisk(prefix, nodeName, disk string) string {
	name := fmt.Sprintf("%s-%d", prefix, time.Now().Unix())
	size := corev1.ResourceList{corev1.ResourceStorage: apiresource.MustParse("1Gi")}
	modes := []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce}

	_, err := suite.Clientset.CoreV1().PersistentVolumes().Create(suite.ctx, &corev1.PersistentVolume{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec: corev1.PersistentVolumeSpec{
			Capacity:                      size,
			AccessModes:                   modes,
			StorageClassName:              name,
			PersistentVolumeReclaimPolicy: corev1.PersistentVolumeReclaimRetain,
			PersistentVolumeSource:        corev1.PersistentVolumeSource{Local: &corev1.LocalVolumeSource{Path: disk, FSType: new("xfs")}},
			NodeAffinity: &corev1.VolumeNodeAffinity{Required: &corev1.NodeSelector{NodeSelectorTerms: []corev1.NodeSelectorTerm{{
				MatchExpressions: []corev1.NodeSelectorRequirement{
					{Key: corev1.LabelHostname, Operator: corev1.NodeSelectorOpIn, Values: []string{nodeName}},
				},
			}}}},
		},
	}, metav1.CreateOptions{})
	suite.Require().NoError(err)

	suite.T().Cleanup(func() {
		// the context of the test may have expired
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()

		suite.Clientset.CoreV1().PersistentVolumeClaims(volumeTestNamespace).Delete(ctx, name, metav1.DeleteOptions{}) //nolint:errcheck
		suite.Clientset.CoreV1().PersistentVolumes().Delete(ctx, name, metav1.DeleteOptions{})                         //nolint:errcheck
	})

	_, err = suite.Clientset.CoreV1().PersistentVolumeClaims(volumeTestNamespace).Create(suite.ctx, &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes:      modes,
			StorageClassName: new(name),
			VolumeName:       name,
			Resources:        corev1.VolumeResourceRequirements{Requests: size},
		},
	}, metav1.CreateOptions{})
	suite.Require().NoError(err)

	return name
}

// logDenials prints what SELinux has denied on the node, once per kind of denial.
func (suite *SELinuxSuite) logDenials(nodeIP string) {
	nodeCtx := client.WithNode(suite.ctx, nodeIP)

	dmesg, err := suite.Client.Dmesg(nodeCtx, false, false)
	suite.Require().NoError(err)

	audit, err := suite.Client.Logs(nodeCtx, constants.SystemContainerdNamespace, common.ContainerDriver_CONTAINERD, "auditd", false, -1)
	suite.Require().NoError(err)

	var seen []string

	for line := range strings.SplitSeq(suite.readStream(dmesg)+"\n"+suite.readStream(audit), "\n") {
		_, denial, ok := strings.Cut(line, "avc:  denied")
		if !ok || slices.Contains(seen, denial) {
			continue
		}

		seen = append(seen, denial)
	}

	suite.T().Logf("%d denials on %s:\n%s", len(seen), nodeIP, strings.Join(seen, "\n"))
}
