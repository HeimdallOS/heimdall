// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package etcd

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strconv"

	"github.com/siderolabs/go-cmd/pkg/cmd/proc/reaper"

	"github.com/siderolabs/talos/internal/app/machined/pkg/system/events"
	"github.com/siderolabs/talos/internal/app/machined/pkg/system/runner"
	"github.com/siderolabs/talos/internal/app/machined/pkg/system/runner/process"
	"github.com/siderolabs/talos/internal/pkg/capability"
	"github.com/siderolabs/talos/internal/pkg/etcdbackup"
	"github.com/siderolabs/talos/internal/pkg/selinux/selabel"
	"github.com/siderolabs/talos/pkg/machinery/constants"
)

var errNotPruned = errors.New("old snapshots could not be deleted, see \"talosctl logs " + constants.EtcdBackupProcessID + "\"")

// upload runs the etcd-backup process and waits for it. The process gets the snapshot as its standard
// input, so it needs no access to the file system. The error is errNotPruned if the snapshot is saved.
func (ctrl *BackupController) upload(ctx context.Context, spec *BackupSpec, object etcdbackup.Object, snapshot string) error {
	uploader := process.NewRunner(
		false, &runner.Args{
			ID:          constants.EtcdBackupProcessID,
			ProcessArgs: uploadArgs(spec, object),
		},
		append(uploadOptions(spec, snapshot), runner.WithLoggingManager(ctrl.Logging))...,
	)

	if err := uploader.Open(); err != nil {
		return fmt.Errorf("preparing the upload: %w", err)
	}

	defer uploader.Close() //nolint:errcheck

	if _, err := uploader.Run(ctx, func(events.ServiceState, string, ...any) {}, nil); err != nil {
		return uploadError(err)
	}

	// The runner reports no error when it stops the process because the context has ended.
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("uploading the snapshot: %w", err)
	}

	return nil
}

// uploadArgs must not have a secret, because every user on the node can read them.
func uploadArgs(spec *BackupSpec, object etcdbackup.Object) []string {
	return []string{
		"/usr/bin/" + constants.EtcdBackupProcessID,
		"--endpoint=" + spec.Endpoint,
		"--region=" + spec.Region,
		"--bucket=" + spec.Bucket,
		"--key=" + object.Key,
		"--hmac=" + object.HMAC,
		"--keep=" + strconv.Itoa(spec.Keep),
	}
}

// uploadOptions leaves the process nothing but the snapshot and the access to the bucket. In particular,
// the process does not get the HMAC key.
func uploadOptions(spec *BackupSpec, snapshot string) []runner.Option {
	return []runner.Option{
		runner.WithEnv(append([]string{
			etcdbackup.AccessKeyIDEnv + "=" + spec.Secrets.AccessKeyID,
			etcdbackup.SecretAccessKeyEnv + "=" + spec.Secrets.SecretAccessKey,
			constants.EnvEtcdBackupGomemlimit(),
		}, spec.Environment...)),
		runner.WithOnlyOwnEnv(),
		runner.WithStdinFile(snapshot),
		runner.WithDroppedCapabilities(capability.AllCapabilitiesSetLowercase()),
		runner.WithUID(constants.EtcdBackupUserID),
		runner.WithGID(constants.EtcdBackupUserID),
		runner.WithSelinuxLabel(selabel.EtcdBackup()),
		runner.WithCgroupPath(constants.CgroupEtcdBackup),
	}
}

func uploadError(err error) error {
	if exitStatus(err) == constants.EtcdBackupExitNotPruned {
		return errNotPruned
	}

	return fmt.Errorf("uploading the snapshot, see \"talosctl logs %s\": %w", constants.EtcdBackupProcessID, err)
}

// exitStatus returns 0 if the process has not ended by itself.
func exitStatus(err error) int {
	if exit, ok := errors.AsType[*reaper.ExitError](err); ok {
		return exit.ExitCode
	}

	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		return exit.ExitCode()
	}

	return 0
}
