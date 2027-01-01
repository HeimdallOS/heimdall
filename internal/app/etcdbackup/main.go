// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

// Package etcdbackup uploads one encrypted etcd snapshot to S3.
//
// machined starts it as /usr/bin/etcd-backup for every scheduled snapshot. The S3 client talks to a
// server outside the cluster, so it runs outside machined, with a user, an SELinux domain and a
// memory limit of its own. It gets the snapshot already encrypted, on its standard input, and its HMAC,
// but not the HMAC key. It has no access to etcd.
package etcdbackup

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/siderolabs/talos/internal/pkg/etcdbackup"
	"github.com/siderolabs/talos/pkg/machinery/constants"
	"github.com/siderolabs/talos/pkg/startup"
)

// Main is the entrypoint of the etcd-backup process.
func Main() {
	log.SetFlags(0)

	startup.LimitMaxProcs(constants.EtcdBackupMaxProcs)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)

	err := run(ctx, os.Args[1:], os.Stdin)

	stop()

	if err != nil {
		log.Print(err)
		os.Exit(exitCode(err))
	}
}

// exitCode lets machined tell a backup without cleanup from a failed backup.
func exitCode(err error) int {
	var pruneErr *etcdbackup.PruneError

	if errors.As(err, &pruneErr) {
		return constants.EtcdBackupExitNotPruned
	}

	return 1
}

func run(ctx context.Context, args []string, snapshot *os.File) error {
	var (
		options etcdbackup.Options
		object  etcdbackup.Object
		keep    int
	)

	flags := flag.NewFlagSet(constants.EtcdBackupProcessID, flag.ContinueOnError)
	flags.StringVar(&options.Endpoint, "endpoint", "", "HTTPS endpoint of the S3 service")
	flags.StringVar(&options.Region, "region", "", "signing region of the bucket")
	flags.StringVar(&options.Bucket, "bucket", "", "bucket for the snapshots")
	flags.StringVar(&object.Key, "key", "", "object key of the snapshot")
	flags.StringVar(&object.HMAC, "hmac", "", "HMAC of the object key and the snapshot")
	flags.IntVar(&keep, "keep", 0, "number of snapshots to keep, including this one, or 0 to never delete a snapshot")

	if err := flags.Parse(args); err != nil {
		return fmt.Errorf("reading the arguments: %w", err)
	}

	// The credentials are not arguments, because every user on the node can read those.
	options.AccessKeyID = os.Getenv(etcdbackup.AccessKeyIDEnv)
	options.SecretAccessKey = os.Getenv(etcdbackup.SecretAccessKeyEnv)

	if options.AccessKeyID == "" || options.SecretAccessKey == "" {
		return errors.New("the environment has no credentials for the bucket")
	}

	size, err := snapshot.Seek(0, io.SeekEnd)
	if err != nil {
		return fmt.Errorf("reading the size of the snapshot: %w", err)
	}

	ctx, cancel := context.WithTimeout(ctx, constants.EtcdBackupTimeout)
	defer cancel()

	if err := etcdbackup.NewStore(options).Save(ctx, object, snapshot, size, keep); err != nil {
		return fmt.Errorf("saving the snapshot in bucket %q at %s: %w", options.Bucket, options.Endpoint, err)
	}

	log.Printf("saved snapshot %q, %d bytes, in bucket %q", object.Key, size, options.Bucket)

	return nil
}
