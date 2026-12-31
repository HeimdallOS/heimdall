// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package container

import (
	"errors"
	"fmt"

	"github.com/siderolabs/talos/pkg/machinery/config/config"
)

// validateEtcdBackup checks what the EtcdBackupConfig document needs from the other documents.
//
// Without this check the node would accept the configuration and then never take a backup.
func validateEtcdBackup(container *Container) error {
	backup := container.EtcdBackupConfig()
	if backup == nil {
		return nil
	}

	var errs []error

	if identity := container.DiscoveryIdentityConfig(); identity == nil || identity.ClusterID() == "" {
		errs = append(errs, errors.New("cluster ID (.cluster.id or DiscoveryIdentityConfig) should be set when etcd backups (EtcdBackupConfig) are enabled"))
	}

	if accessKeyID, secretAccessKey := config.EtcdBackupCredentials(container); accessKeyID == "" || secretAccessKey == "" {
		errs = append(errs, fmt.Errorf("EtcdBackupConfig: credentialsSecret %q should name an InlineDataVolumeConfig with \"secret: true\" and the files %q and %q",
			backup.CredentialsVolume(), config.EtcdBackupAccessKeyIDFile, config.EtcdBackupSecretAccessKeyFile))
	}

	return errors.Join(errs...)
}
