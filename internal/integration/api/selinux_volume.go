// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

//go:build integration_api

package api

import (
	"context"
	"fmt"
	"path/filepath"
	"time"

	"github.com/siderolabs/go-retry/retry"
	corev1 "k8s.io/api/core/v1"
	apiresource "k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/siderolabs/talos/internal/integration/base"
	"github.com/siderolabs/talos/pkg/machinery/api/storage"
	"github.com/siderolabs/talos/pkg/machinery/client"
	"github.com/siderolabs/talos/pkg/machinery/config/machine"
)

const volumeTestNamespace = "kube-system"

// TestNewVolume checks that a pod can use a volume that has just been formatted. Its files have no SELinux
// label, so the kubelet and the CRI have to prepare them for the pod.
func (suite *SELinuxSuite) TestNewVolume() {
	if suite.Cluster == nil || suite.Cluster.Provisioner() != base.ProvisionerQEMU {
		suite.T().Skip("skipping, the test formats a disk")
	}

	nodeIP := suite.RandomDiscoveredNodeInternalIP(machine.TypeWorker)

	node, err := suite.GetK8sNodeByInternalIP(suite.ctx, nodeIP)
	suite.Require().NoError(err)

	disks := suite.UserDisks(suite.ctx, nodeIP)

	for i, test := range []struct {
		name    string
		fsGroup int64 // zero when the pod sets none
	}{
		{name: "plain"},
		{name: "fsgroup", fsGroup: 2000},
	} {
		suite.Run(test.name, func() {
			if len(disks) <= i {
				suite.T().Skipf("skipping, the test needs %d free disks and %s has %d", i+1, node.Name, len(disks))
			}

			suite.formatDisk(nodeIP, disks[i])

			claim := suite.claimDisk("selinux-volume-"+test.name, node.Name, disks[i])

			pod, err := suite.NewPod("selinux-volume")
			suite.Require().NoError(err)

			pod = pod.WithNamespace(volumeTestNamespace).WithNodeName(node.Name).WithPersistentVolumeClaim(claim, "/data")
			if test.fsGroup != 0 {
				pod = pod.WithFSGroup(test.fsGroup)
			}

			// a pod that does not start would keep the disk mounted
			suite.T().Cleanup(func() { pod.Delete(context.Background()) }) //nolint:errcheck

			suite.Require().NoError(pod.Create(suite.ctx, 2*time.Minute))

			_, stderr, err := pod.Exec(suite.ctx, "echo ok > /data/log && cat /data/log")
			suite.Require().NoError(err, "the pod cannot use its volume: %s", stderr)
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
		Name: name,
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
		Name: name,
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
