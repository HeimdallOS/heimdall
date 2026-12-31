// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package talos

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/siderolabs/crypto/x509"
	"github.com/spf13/cobra"

	"github.com/siderolabs/talos/cmd/talosctl/pkg/talos/helpers"
	"github.com/siderolabs/talos/cmd/talosctl/pkg/talos/safeout"
	"github.com/siderolabs/talos/pkg/cluster"
	"github.com/siderolabs/talos/pkg/machinery/client"
	clientconfig "github.com/siderolabs/talos/pkg/machinery/client/config"
	"github.com/siderolabs/talos/pkg/machinery/config"
	"github.com/siderolabs/talos/pkg/machinery/config/encoder"
	"github.com/siderolabs/talos/pkg/machinery/config/generate/secrets"
	"github.com/siderolabs/talos/pkg/machinery/fileutils"
	"github.com/siderolabs/talos/pkg/rotate/pki/etcd"
	"github.com/siderolabs/talos/pkg/rotate/pki/kubernetes"
	"github.com/siderolabs/talos/pkg/rotate/pki/talos"
)

var rotateCACmdFlags struct {
	clusterState     clusterNodes
	forceEndpoint    string
	output           string
	newCAOutput      string
	waitBeforeSwitch time.Duration
	withExamples     bool
	withDocs         bool
	dryRun           bool
	rotateTalos      bool
	rotateKubernetes bool
	removeOtherCAs   bool
	withPQC          bool
	// talosPQC is set from withPQC only if the flag was specified.
	talosPQC   *bool
	rotateEtcd bool
}

const (
	rotateCAWithPQCFlagName          = "with-pqc"
	rotateCAWaitBeforeSwitchFlagName = "wait-before-switch"

	// rotateCANewCAFileName is the name of the file with the certificate of the new HeimdallOS API CA.
	rotateCANewCAFileName = "talos-ca.crt"
)

// rotateCACmd represents the rotate-ca command.
var rotateCACmd = &cobra.Command{
	Use:   "rotate-ca",
	Short: "Rotate cluster CAs (HeimdallOS API, Kubernetes API and etcd).",
	Long: `The command can rotate the HeimdallOS and Kubernetes API root CAs, and the etcd CA.
By default the HeimdallOS API and Kubernetes CAs are rotated, but you can choose which CAs to rotate.
The command starts by generating new CAs, and gracefully applying it to the cluster.
The new HeimdallOS API CA keeps the key type of the current one (e.g. a post-quantum ML-DSA CA stays ML-DSA),
except for an Ed25519 HeimdallOS API CA, which is replaced with an ECDSA P-384 one.
Use --with-pqc to rotate the HeimdallOS API CA to a post-quantum ML-DSA one (requires Talos 1.15+ on every node),
or --with-pqc=false to rotate a post-quantum HeimdallOS API CA back to an ECDSA P-384 one.

Clients which verify the certificates of the nodes have to know the new HeimdallOS API CA before
the nodes switch to it. The command saves the certificate of the new CA to a file before it changes anything,
and with --wait-before-switch it waits between adding the new CA to the nodes and switching to it.
Do not wait if the key of the old CA has leaked.

For Kubernetes, the command only rotates the API server issuing CA, and other Kubernetes
PKI can be rotated by applying machine config changes to the controlplane nodes.
The command restarts the kubelet on each node in turn, and stops with an error if a kubelet
is not healthy again within 5 minutes.

If a rotation of the HeimdallOS API CA or the Kubernetes CA was interrupted, the nodes may still accept the CA it should
have replaced, and running the command again does not remove that CA. The command lists such CAs at the end,
also in dry-run mode. Use --remove-other-cas to remove all of them.

The etcd CA rotation should be enabled explicitly with the '--etcd' flag, and it requires
the etcd CA to be configured with the EtcdCAConfig machine configuration document.
While the etcd CA is rotated, etcd and kube-apiserver are restarted twice on each
control plane node (one node at a time).`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		err := rotateCACmdFlags.clusterState.InitNodeInfos()
		if err != nil {
			return err
		}

		if rotateCACmdFlags.waitBeforeSwitch < 0 {
			return fmt.Errorf("--%s can't be negative", rotateCAWaitBeforeSwitchFlagName)
		}

		if cmd.Flags().Changed(rotateCAWithPQCFlagName) {
			rotateCACmdFlags.talosPQC = &rotateCACmdFlags.withPQC
		}

		ctx := cmd.Context()

		clientFactory, err := NewClientFactory(ctx, &rotateCACmdFlags)
		if err != nil {
			return err
		}

		defer clientFactory.Close() //nolint:errcheck

		ctx, c, _, err := clientFactory.BuildClientEnforceSingleNode(ctx, "rotate-ca")
		if err != nil {
			return err
		}

		return rotateCA(ctx, c)
	},
}

//nolint:gocyclo
func rotateCA(ctx context.Context, c *client.Client) error {
	commentsFlags := encoder.CommentsDisabled
	if rotateCACmdFlags.withDocs {
		commentsFlags |= encoder.CommentsDocs
	}

	if rotateCACmdFlags.withExamples {
		commentsFlags |= encoder.CommentsExamples
	}

	encoderOpt := encoder.WithComments(commentsFlags)

	clusterInfo, err := buildClusterInfo(ctx, c, rotateCACmdFlags.clusterState)
	if err != nil {
		return err
	}

	if rotateCACmdFlags.rotateTalos {
		var newTalosconfig *clientconfig.Config

		newTalosconfig, err = rotateTalosCA(ctx, c, encoderOpt, clusterInfo)
		if err != nil {
			return fmt.Errorf("error rotating HeimdallOS API CA: %w", err)
		}

		if !rotateCACmdFlags.dryRun { // in dry-run mode we skip this step
			// re-create client with new Talos PKI
			c, err = client.New(ctx, client.WithConfig(newTalosconfig))
			if err != nil {
				return fmt.Errorf("failed to create new client with rotated HeimdallOS API CA: %w", err)
			}
		}
	}

	if rotateCACmdFlags.rotateKubernetes {
		if err = rotateKubernetesCA(ctx, c, encoderOpt, clusterInfo); err != nil {
			return fmt.Errorf("error rotating Kubernetes CA: %w", err)
		}
	}

	if rotateCACmdFlags.rotateEtcd {
		if err = rotateEtcdCA(ctx, c, encoderOpt, clusterInfo); err != nil {
			return fmt.Errorf("error rotating etcd CA: %w", err)
		}
	}

	return nil
}

func rotateTalosCA(ctx context.Context, oldClient *client.Client, encoderOpt encoder.Option, clusterInfo cluster.Info) (*clientconfig.Config, error) {
	oldTalosconfig, err := clientconfig.Open(GlobalArgs.Talosconfig)
	if err != nil {
		return nil, fmt.Errorf("failed to open config file %q: %w", GlobalArgs.Talosconfig, err)
	}

	configContext := oldTalosconfig.Context

	if GlobalArgs.CmdContext != "" {
		configContext = GlobalArgs.CmdContext
	}

	talosconfigSaved := false

	options := talos.Options{
		DryRun: rotateCACmdFlags.dryRun,

		CurrentClient: oldClient,
		ClusterInfo:   clusterInfo,

		ContextName: configContext,
		Endpoints:   oldClient.GetEndpoints(),

		// NewTalosCA is not set, so the new CA is generated with the same key type as the current one (Ed25519 is replaced with ECDSA P-384), unless --with-pqc is specified
		PQC: rotateCACmdFlags.talosPQC,

		RemoveOtherCAs: rotateCACmdFlags.removeOtherCAs,

		SaveTalosconfig: func(talosconfig *clientconfig.Config) error {
			safeout.Printf("> Writing new talosconfig to %q, until the rotation is done it trusts both HeimdallOS API CAs\n", rotateCACmdFlags.output)

			if err := talosconfig.Save(rotateCACmdFlags.output); err != nil {
				return err
			}

			talosconfigSaved = true

			return nil
		},

		SaveNewCA: func(certificate []byte) error {
			return saveNewTalosCA(rotateCACmdFlags.output, rotateCACmdFlags.newCAOutput, certificate)
		},
		WaitBeforeSwitch: rotateCACmdFlags.waitBeforeSwitch,

		EncoderOption: encoderOpt,

		Printf: func(format string, args ...any) { safeout.Printf(format, args...) },
	}

	newTalosconfig, err := talos.Rotate(ctx, options)
	if err != nil {
		if talosconfigSaved {
			safeout.Printf("> The rotation did not finish, use the talosconfig in %q to access the nodes, it works with the old and the new HeimdallOS API CA\n", rotateCACmdFlags.output)
		}

		return nil, err
	}

	if rotateCACmdFlags.dryRun {
		safeout.Println("> Dry-run mode enabled, no changes were made to the cluster, re-run with `--dry-run=false` to apply the changes.")

		return nil, nil
	}

	safeout.Printf("> Writing new talosconfig to %q\n", rotateCACmdFlags.output)

	return newTalosconfig, newTalosconfig.Save(rotateCACmdFlags.output)
}

// saveNewTalosCA writes the certificate of the new CA next to the new talosconfig, unless another path is given.
func saveNewTalosCA(talosconfigPath, path string, certificate []byte) error {
	if path == "" {
		path = filepath.Join(filepath.Dir(talosconfigPath), rotateCANewCAFileName)
	}

	safeout.Printf("> Writing the certificate of the new HeimdallOS API CA to %q\n", path)

	// the new talosconfig usually goes to the same directory, so create it as private as the talosconfig needs it
	if err := os.MkdirAll(filepath.Dir(path), fileutils.SecretDirMode); err != nil {
		return fmt.Errorf("error creating the directory for the certificate: %w", err)
	}

	if err := os.WriteFile(path, certificate, 0o644); err != nil {
		return fmt.Errorf("error writing the certificate: %w", err)
	}

	return nil
}

func rotateKubernetesCA(ctx context.Context, c *client.Client, encoderOpt encoder.Option, clusterInfo cluster.Info) error {
	newCA, err := secrets.NewKubernetesCA(time.Now(), config.TalosVersionCurrent)
	if err != nil {
		return fmt.Errorf("error generating new Kubernetes CA: %w", err)
	}

	options := kubernetes.Options{
		DryRun: rotateCACmdFlags.dryRun,

		TalosClient: c,
		ClusterInfo: clusterInfo,

		KubernetesEndpoint: rotateCACmdFlags.forceEndpoint,

		NewKubernetesCA: x509.NewCertificateAndKeyFromCertificateAuthority(newCA),

		RemoveOtherCAs: rotateCACmdFlags.removeOtherCAs,

		EncoderOption: encoderOpt,

		Printf: func(format string, args ...any) { safeout.Printf(format, args...) },
	}

	if err = kubernetes.Rotate(ctx, options); err != nil {
		return err
	}

	if rotateCACmdFlags.dryRun {
		safeout.Println("> Dry-run mode enabled, no changes were made to the cluster, re-run with `--dry-run=false` to apply the changes.")

		return nil
	}

	safeout.Printf("> Kubernetes CA rotation done, new 'kubeconfig' can be fetched with `talosctl kubeconfig`.\n")

	return nil
}

func rotateEtcdCA(ctx context.Context, c *client.Client, encoderOpt encoder.Option, clusterInfo cluster.Info) error {
	newCA, err := secrets.NewEtcdCA(time.Now(), config.TalosVersionCurrent)
	if err != nil {
		return fmt.Errorf("error generating new etcd CA: %w", err)
	}

	options := etcd.Options{
		DryRun: rotateCACmdFlags.dryRun,

		TalosClient: c,
		ClusterInfo: clusterInfo,

		KubernetesEndpoint: rotateCACmdFlags.forceEndpoint,

		NewEtcdCA: x509.NewCertificateAndKeyFromCertificateAuthority(newCA),

		EncoderOption: encoderOpt,

		Printf: func(format string, args ...any) { safeout.Printf(format, args...) },
	}

	if err = etcd.Rotate(ctx, options); err != nil {
		return err
	}

	if rotateCACmdFlags.dryRun {
		safeout.Println("> Dry-run mode enabled, no changes were made to the cluster, re-run with `--dry-run=false` to apply the changes.")

		return nil
	}

	safeout.Printf("> etcd CA rotation done.\n")

	return nil
}

func init() {
	addCommand(rotateCACmd)
	rotateCACmd.Flags().StringVar(&rotateCACmdFlags.clusterState.InitNode, "init-node", "", "specify IPs of init node")
	rotateCACmd.Flags().StringSliceVar(&rotateCACmdFlags.clusterState.ControlPlaneNodes, "control-plane-nodes", nil, "specify IPs of control plane nodes")
	rotateCACmd.Flags().StringSliceVar(&rotateCACmdFlags.clusterState.WorkerNodes, "worker-nodes", nil, "specify IPs of worker nodes")
	helpers.KubernetesEndpointVar(rotateCACmd.Flags(), &rotateCACmdFlags.forceEndpoint, "k8s-endpoint", "", "use endpoint instead of kubeconfig default")
	rotateCACmd.Flags().BoolVarP(&rotateCACmdFlags.withExamples, "with-examples", "", true, "patch all machine configs with the commented examples")
	rotateCACmd.Flags().BoolVarP(&rotateCACmdFlags.withDocs, "with-docs", "", true, "patch all machine configs adding the documentation for each field")
	rotateCACmd.Flags().StringVarP(&rotateCACmdFlags.output, "output", "o", "talosconfig", "path to the output new `talosconfig`, written before the nodes switch to the new HeimdallOS API CA")
	rotateCACmd.Flags().StringVar(&rotateCACmdFlags.newCAOutput, "new-ca-output", "",
		"path to the output certificate of the new HeimdallOS API CA (default \""+rotateCANewCAFileName+"\" next to the new talosconfig)")
	rotateCACmd.Flags().DurationVar(&rotateCACmdFlags.waitBeforeSwitch, rotateCAWaitBeforeSwitchFlagName, 0,
		"time to wait between adding the new HeimdallOS API CA to the nodes and switching to it, so that clients can pick it up")
	rotateCACmd.Flags().BoolVarP(&rotateCACmdFlags.dryRun, "dry-run", "", true, "dry-run mode (no changes to the cluster)")
	rotateCACmd.Flags().BoolVarP(&rotateCACmdFlags.rotateTalos, "talos", "", true, "rotate HeimdallOS API CA")
	rotateCACmd.Flags().BoolVarP(&rotateCACmdFlags.rotateKubernetes, "kubernetes", "", true, "rotate Kubernetes API CA")
	rotateCACmd.Flags().BoolVar(&rotateCACmdFlags.removeOtherCAs, "remove-other-cas", false,
		"also remove all other accepted CAs of the rotated HeimdallOS and Kubernetes APIs from the nodes, such as one left by an interrupted rotation")
	rotateCACmd.Flags().BoolVar(&rotateCACmdFlags.withPQC, rotateCAWithPQCFlagName, false,
		"rotate the HeimdallOS API CA to a post-quantum (ML-DSA) one, or with --with-pqc=false rotate it back to ECDSA P-384 (by default the key type is kept, Ed25519 is replaced with P-384)")
	rotateCACmd.Flags().BoolVarP(&rotateCACmdFlags.rotateEtcd, "etcd", "", false, "rotate etcd CA")
}
