// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package etcd

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/cosi-project/runtime/pkg/controller"
	"github.com/cosi-project/runtime/pkg/safe"
	"github.com/cosi-project/runtime/pkg/state"

	"github.com/siderolabs/talos/internal/pkg/environment"
	configconfig "github.com/siderolabs/talos/pkg/machinery/config/config"
	"github.com/siderolabs/talos/pkg/machinery/resources/config"
)

// BackupSpec is everything a backup needs from the machine configuration.
type BackupSpec struct {
	Interval                 time.Duration
	Keep                     int
	Recipients               []string
	ClusterID                string
	Endpoint, Region, Bucket string
	// Secrets has the credentials for the bucket and the HMAC key.
	Secrets configconfig.EtcdBackupSecrets
	// Environment has the proxy settings, among others.
	Environment []string
}

// readBackupSpec returns nil if this node takes no backups.
func readBackupSpec(ctx context.Context, r controller.Reader) (*BackupSpec, error) {
	machineConfig, err := safe.ReaderGetByID[*config.MachineConfig](ctx, r, config.ActiveID)
	if state.IsNotFoundError(err) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("reading the machine configuration: %w", err)
	}

	cfg := machineConfig.Config()

	if cfg.Machine() == nil || !cfg.Machine().Type().IsControlPlane() || cfg.EtcdBackupConfig() == nil {
		return nil, nil
	}

	return newBackupSpec(cfg)
}

func newBackupSpec(cfg configconfig.Config) (*BackupSpec, error) {
	backup := cfg.EtcdBackupConfig()

	identity := cfg.DiscoveryIdentityConfig()
	if identity == nil || identity.ClusterID() == "" {
		return nil, errors.New("etcd backups need a cluster ID, set .cluster.id or a DiscoveryIdentityConfig document")
	}

	secrets, err := configconfig.ReadEtcdBackupSecrets(cfg, backup)
	if err != nil {
		return nil, fmt.Errorf("reading the secrets for the etcd backups: %w", err)
	}

	return &BackupSpec{
		Interval:    backup.Interval(),
		Keep:        backup.Keep(),
		Recipients:  backup.Recipients(),
		ClusterID:   identity.ClusterID(),
		Endpoint:    backup.Endpoint(),
		Region:      backup.Region(),
		Bucket:      backup.Bucket(),
		Secrets:     secrets,
		Environment: sortedEnvironment(cfg),
	}, nil
}

// sortedEnvironment always returns the variables in the same order, so that two specs can be compared.
// A variable that is set more than once keeps the order of its values.
func sortedEnvironment(cfg configconfig.Config) []string {
	variables := environment.Get(cfg)

	slices.SortStableFunc(variables, func(a, b string) int {
		nameA, _, _ := strings.Cut(a, "=")
		nameB, _, _ := strings.Cut(b, "=")

		return strings.Compare(nameA, nameB)
	})

	return variables
}
