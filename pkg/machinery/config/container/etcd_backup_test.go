// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package container_test

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/siderolabs/talos/pkg/machinery/config/config"
	"github.com/siderolabs/talos/pkg/machinery/config/container"
	"github.com/siderolabs/talos/pkg/machinery/config/types/block"
	"github.com/siderolabs/talos/pkg/machinery/config/types/etcd"
	"github.com/siderolabs/talos/pkg/machinery/config/types/v1alpha1"
)

func TestEtcdBackupNeedsOtherDocuments(t *testing.T) {
	const (
		noCluster     = "cluster ID"
		noCredentials = `credentialsSecret "s3" should name an InlineDataVolumeConfig`
		shortKey      = `the file "hmacKey" in the InlineDataVolumeConfig "s3" should have at least 32 characters`
	)

	files := map[string]block.InlineDataVolumeFileV1Alpha1{
		"accessKeyID":     {FileContents: "id"},
		"secretAccessKey": {FileContents: "secret"},
		"hmacKey":         {FileContents: strings.Repeat("k", 32) + "\n"},
	}

	without := func(name string) map[string]block.InlineDataVolumeFileV1Alpha1 {
		rest := maps.Clone(files)
		delete(rest, name)

		return rest
	}

	short := without("hmacKey")
	short["hmacKey"] = block.InlineDataVolumeFileV1Alpha1{FileContents: strings.Repeat("k", 31) + "\n"}

	for _, tc := range []struct {
		name      string
		clusterID string
		volume    string
		secret    bool
		files     map[string]block.InlineDataVolumeFileV1Alpha1
		expected  []string
	}{
		{"everything is there", "id", "s3", true, files, nil},
		{"no cluster ID", "", "s3", true, files, []string{noCluster}},
		{"another volume", "id", "s4", true, files, []string{noCredentials}},
		{"a volume that is not secret", "id", "s3", false, files, []string{noCredentials}},
		{"no secret access key", "id", "s3", true, without("secretAccessKey"), []string{noCredentials}},
		{"no HMAC key", "id", "s3", true, without("hmacKey"), []string{noCredentials}},
		{"a short HMAC key", "id", "s3", true, short, []string{shortKey}},
		{"nothing is there", "", "s4", false, nil, []string{noCluster, noCredentials}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			volume := block.NewInlineDataVolumeConfigV1Alpha1()
			volume.MetaName = tc.volume
			volume.SecretConfig = tc.secret
			volume.FilesConfig = tc.files

			documents := []config.Document{
				&v1alpha1.Config{MachineConfig: &v1alpha1.MachineConfig{MachineType: "controlplane"}, ClusterConfig: &v1alpha1.ClusterConfig{ClusterID: tc.clusterID}},
				volume,
				&etcd.BackupConfigV1Alpha1{BackupCredentialsSecret: "s3"},
			}

			cfg, err := container.New(documents...)
			require.NoError(t, err)

			_, err = cfg.Validate(validationMode{})
			require.Error(t, err, "the other settings of the test documents are not valid")

			for _, message := range []string{noCluster, noCredentials, shortKey} {
				if slices.Contains(tc.expected, message) {
					require.ErrorContains(t, err, message)
				} else {
					require.NotContains(t, err.Error(), message)
				}
			}
		})
	}
}
