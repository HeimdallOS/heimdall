// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package talos

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	snapshot "go.etcd.io/etcd/etcdutl/v3/snapshot"

	"github.com/siderolabs/talos/cmd/talosctl/pkg/talos/safeout"
	"github.com/siderolabs/talos/internal/pkg/etcdbackup"
	"github.com/siderolabs/talos/pkg/logging"
	machineapi "github.com/siderolabs/talos/pkg/machinery/api/machine"
)

var bootstrapCmdFlags struct {
	recoverEndpoint, recoverRegion, recoverIdentity, recoverHMACKey string
	recoverFrom                                                     string
	recoverSkipHashCheck                                            bool
}

// bootstrapCmd represents the bootstrap command.
var bootstrapCmd = &cobra.Command{
	Use:   "bootstrap",
	Short: "Bootstrap the etcd cluster on the specified node.",
	Long: `When Talos cluster is created etcd service on control plane nodes enter the join loop waiting
to join etcd peers from other control plane nodes. One node should be picked as the bootstrap node.
When bootstrap command is issued, the node aborts join process and bootstraps etcd cluster as a single node cluster.
Other control plane nodes will join etcd cluster once Kubernetes is bootstrapped on the bootstrap node.

This command should not be used when "init" type node are used.

Talos etcd cluster can be recovered from a known snapshot with '--recover-from=' flag.

With '--recover-from=s3://bucket/key' the command recovers from a scheduled backup (EtcdBackupConfig). It takes
the credentials for the bucket from AWS_ACCESS_KEY_ID and AWS_SECRET_ACCESS_KEY, and decrypts only a snapshot whose
HMAC shows that it comes from the cluster. The decrypted snapshot, with every secret of the cluster, is in the
temporary directory of this computer until the node has it. If the command is killed or the computer crashes,
delete the directory etcd-restore-* there. To use another disk, set TMPDIR (on Windows, TMP).`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		if err := checkRecoverFlags(cmd.Flags()); err != nil {
			return err
		}

		ctx := cmd.Context()

		clientFactory, err := NewClientFactory(ctx, &bootstrapCmdFlags)
		if err != nil {
			return err
		}

		defer clientFactory.Close() //nolint:errcheck

		ctx, c, _, err := clientFactory.BuildClientEnforceSingleNode(ctx, "bootstrap")
		if err != nil {
			return err
		}

		upload := func(path string) error {
			manager := snapshot.NewV3(logging.Wrap(os.Stderr)) //nolint:forbidigo // a zap sink, not a render path

			status, err := manager.Status(path)
			if err != nil {
				return err
			}

			safeout.Printf("recovering from snapshot %q: hash %08x, revision %d, total keys %d, total size %d\n",
				bootstrapCmdFlags.recoverFrom, status.Hash, status.Revision, status.TotalKey, status.TotalSize)

			snapshot, err := os.Open(path)
			if err != nil {
				return fmt.Errorf("error opening snapshot file: %w", err)
			}

			defer snapshot.Close() //nolint:errcheck

			_, err = c.EtcdRecover(ctx, snapshot)
			if err != nil {
				return fmt.Errorf("error uploading snapshot: %w", err)
			}

			return nil
		}

		if source := bootstrapCmdFlags.recoverFrom; strings.HasPrefix(source, s3Scheme) {
			warnAboutOtherCluster(ctx, c.State(), source)

			if err := etcdbackup.Restore(ctx, etcdbackup.RestoreOptions{
				Source:       source,
				Endpoint:     bootstrapCmdFlags.recoverEndpoint,
				Region:       bootstrapCmdFlags.recoverRegion,
				IdentityFile: bootstrapCmdFlags.recoverIdentity,
				HMACKeyFile:  bootstrapCmdFlags.recoverHMACKey,
			}, upload); err != nil {
				return err
			}
		} else if source != "" {
			if err := upload(source); err != nil {
				return err
			}
		}

		if err := c.Bootstrap(ctx, &machineapi.BootstrapRequest{
			RecoverEtcd:          bootstrapCmdFlags.recoverFrom != "",
			RecoverSkipHashCheck: bootstrapCmdFlags.recoverSkipHashCheck,
		}); err != nil {
			return fmt.Errorf("error executing bootstrap: %w", err)
		}

		return nil
	},
}

const s3Scheme = "s3://"

// checkRecoverFlags refuses flags that contradict each other. Without this check a forgotten
// --recover-from would bootstrap an empty cluster, although the user asked for a recovery from S3.
func checkRecoverFlags(flags *pflag.FlagSet) error {
	fromS3 := strings.HasPrefix(bootstrapCmdFlags.recoverFrom, s3Scheme)

	if fromS3 && bootstrapCmdFlags.recoverSkipHashCheck {
		return errors.New("--recover-skip-hash-check does not work with a snapshot from S3")
	}

	for _, name := range []string{"recover-endpoint", "recover-region", "recover-identity", "recover-hmac-key"} {
		flag := flags.Lookup(name)

		switch {
		case fromS3 && flag.Value.String() == "":
			return fmt.Errorf("a snapshot from S3 needs --%s", name)
		case !fromS3 && flag.Changed:
			return fmt.Errorf("--%s needs a snapshot from S3: set --recover-from to s3://bucket/key", name)
		}
	}

	return nil
}

func newRecoverFlags() *pflag.FlagSet {
	flags := pflag.NewFlagSet("recover", pflag.ContinueOnError)
	flags.StringVar(&bootstrapCmdFlags.recoverEndpoint, "recover-endpoint", "", "HTTPS S3 endpoint for --recover-from s3://bucket/key")
	flags.StringVar(&bootstrapCmdFlags.recoverRegion, "recover-region", "", "S3 region for recovery")
	flags.StringVar(&bootstrapCmdFlags.recoverIdentity, "recover-identity", "", "age identity file for S3 recovery")
	flags.StringVar(&bootstrapCmdFlags.recoverHMACKey, "recover-hmac-key", "", "file with the HMAC key of the backups for S3 recovery")
	flags.StringVar(&bootstrapCmdFlags.recoverFrom, "recover-from", "", "recover etcd cluster from the snapshot, a file or s3://bucket/key")
	flags.BoolVar(&bootstrapCmdFlags.recoverSkipHashCheck, "recover-skip-hash-check", false, "skip integrity check when recovering etcd (use when recovering from data directory copy)")

	return flags
}

func init() {
	bootstrapCmd.Flags().AddFlagSet(newRecoverFlags())
	addCommand(bootstrapCmd)
}
