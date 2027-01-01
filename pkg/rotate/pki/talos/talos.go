// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

// Package talos implements safe Talos API PKI rotation for the cluster.
package talos

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/cosi-project/runtime/pkg/safe"
	"github.com/siderolabs/crypto/x509"
	"github.com/siderolabs/go-retry/retry"
	"google.golang.org/grpc/codes"

	"github.com/siderolabs/talos/pkg/cluster"
	machineapi "github.com/siderolabs/talos/pkg/machinery/api/machine"
	"github.com/siderolabs/talos/pkg/machinery/client"
	clientconfig "github.com/siderolabs/talos/pkg/machinery/client/config"
	"github.com/siderolabs/talos/pkg/machinery/config"
	"github.com/siderolabs/talos/pkg/machinery/config/encoder"
	"github.com/siderolabs/talos/pkg/machinery/config/generate/secrets"
	"github.com/siderolabs/talos/pkg/machinery/config/machine"
	"github.com/siderolabs/talos/pkg/machinery/config/types/v1alpha1"
	"github.com/siderolabs/talos/pkg/machinery/pemutils"
	secretsres "github.com/siderolabs/talos/pkg/machinery/resources/secrets"
	"github.com/siderolabs/talos/pkg/machinery/role"
	"github.com/siderolabs/talos/pkg/rotate/pki/internal/helpers"
)

// Options is the input to the Talos API rotation process.
type Options struct {
	// DryRun is the flag to enable dry-run mode.
	//
	// In dry-run mode, the rotation process will not make any changes to the cluster.
	DryRun bool

	// CurrentClient is a Talos client for the existing PKI.
	CurrentClient *client.Client
	// ClusterInfo provides information about cluster topology.
	ClusterInfo cluster.Info

	// ContextName is the context name for the 'talosconfig'.
	ContextName string
	// Endpoints is the list of endpoints for the 'talosconfig'.
	Endpoints []string

	// NewTalosCA is the new CA for Talos API.
	//
	// If not set, a new CA is generated with the same key type as the current Talos CA, unless PQC is set
	// (an Ed25519 CA is replaced with an ECDSA P-384 one, see secrets.RotationKeyTypeOptions).
	NewTalosCA *x509.PEMEncodedCertificateAndKey
	// PQC steers the key type of the generated Talos CA (it is not used if NewTalosCA is set).
	//
	// If nil, the key type of the current Talos CA is kept exactly (except for Ed25519, which is replaced with ECDSA P-384).
	// If true, the new CA is post-quantum (ML-DSA), if false, it is not: a current CA which already matches keeps its exact key type,
	// otherwise the new CA is ML-DSA (see secrets.PQCSignatureAlgorithm) or ECDSA P-384 respectively.
	//
	// A post-quantum Talos CA requires Talos 1.15+ on every node, which is verified before any changes are made.
	PQC *bool

	// SaveTalosconfig is called with a talosconfig for the new PKI before the nodes switch to the new CA.
	//
	// The talosconfig trusts both the old and the new CA, so it works with every node from then on, also if the rotation
	// fails halfway. If it can't be saved, the nodes do not switch. It is not called in dry-run mode.
	SaveTalosconfig func(*clientconfig.Config) error

	// RemoveOtherCAs removes every other accepted CA from the nodes together with the old one.
	//
	// A rotation which was interrupted leaves such a CA, and the next rotation does not know about it. By default other
	// CAs are only listed, as somebody might have added them on purpose.
	RemoveOtherCAs bool

	// SaveNewCA is called with the PEM-encoded certificate of the new CA before anything is changed in the cluster.
	//
	// It lets clients outside of the cluster learn the new CA before the nodes switch to it. If it fails, the rotation
	// does not start. It is not called in dry-run mode, as the CA generated there is thrown away.
	SaveNewCA func(certificate []byte) error
	// WaitBeforeSwitch is the time to wait after every node accepts the new CA and before the nodes switch to it.
	//
	// Clients which verify the certificates of the nodes use this time to pick up the new CA.
	WaitBeforeSwitch time.Duration

	// EncoderOption is the option for encoding machine configuration (while patching).
	EncoderOption encoder.Option

	// Printf is the function used to print messages.
	Printf func(format string, args ...any)
}

type rotator struct {
	opts Options

	currentCA []byte
	// requirePQCSupport is set when the new CA is post-quantum, so every node should support it.
	requirePQCSupport bool
	// otherCAs are the CAs which the nodes accept besides the current and the new one.
	otherCAs helpers.OtherCAs

	intermediateTalosconfig *clientconfig.Config
	newTalosconfig          *clientconfig.Config

	intermediateClient *client.Client
	newClient          *client.Client
}

// Rotate rotates the Talos API PKI.
//
// The process overview:
//   - fetch current information
//   - save the certificate of the new CA (if requested)
//   - verify connectivity with the existing PKI
//   - add new Talos CA as accepted
//   - verify connectivity with the intermediate PKI
//   - save the talosconfig which works with both CAs (if requested)
//   - wait for the clients to pick up the new CA (if requested)
//   - make new CA issuing, old CA is still accepted
//   - verify connectivity with the new PKI
//   - remove old Talos CA, and the other CAs (if requested)
//   - verify connectivity with the new PKI
//   - list the other CAs which the nodes still accept.
func Rotate(ctx context.Context, opts Options) (*clientconfig.Config, error) {
	r := rotator{
		opts:     opts,
		otherCAs: helpers.OtherCAs{API: "HeimdallOS API", ConfigField: "machine.acceptedCAs"},
	}

	defer func() {
		if r.intermediateClient != nil {
			r.intermediateClient.Close() //nolint:errcheck
		}

		if r.newClient != nil {
			r.newClient.Close() //nolint:errcheck
		}
	}()

	err := r.rotate(ctx)

	return r.newTalosconfig, err
}

//nolint:gocyclo
func (r *rotator) rotate(ctx context.Context) error {
	r.printIntro()

	if err := r.fetchCurrentCA(ctx); err != nil {
		return err
	}

	if err := r.prepareNewCA(); err != nil {
		return err
	}

	if err := r.generateClients(ctx); err != nil {
		return err
	}

	if err := r.verifyConnectivity(ctx, r.opts.CurrentClient, "existing PKI"); err != nil {
		return err
	}

	if err := r.addNewCAAccepted(ctx); err != nil {
		return err
	}

	if err := r.verifyConnectivity(ctx, r.intermediateClient, "new client cert, but old server CA"); err != nil {
		return err
	}

	if err := r.saveTalosconfig(); err != nil {
		return err
	}

	if err := r.waitBeforeSwitch(ctx); err != nil {
		return err
	}

	if err := r.swapCAs(ctx); err != nil {
		return err
	}

	if err := r.verifyConnectivity(ctx, r.newClient, "new PKI"); err != nil {
		return err
	}

	if err := r.dropOldCA(ctx); err != nil {
		return err
	}

	if err := r.verifyConnectivity(ctx, r.newClient, "new PKI"); err != nil {
		return err
	}

	return r.reportOtherCAs(ctx)
}

func (r *rotator) printIntro() {
	r.opts.Printf("> Starting HeimdallOS API PKI rotation, dry-run mode %v...\n", r.opts.DryRun)
	r.opts.Printf("> Using config context: %q\n", r.opts.ContextName)
	r.opts.Printf("> Using HeimdallOS API endpoints: %q\n", r.opts.Endpoints)

	r.opts.Printf("> Cluster topology:\n")

	r.opts.Printf(
		"  - control plane nodes: %q\n",
		append(
			helpers.MapToInternalIP(r.opts.ClusterInfo.NodesByType(machine.TypeInit)),
			helpers.MapToInternalIP(r.opts.ClusterInfo.NodesByType(machine.TypeControlPlane))...,
		),
	)
	r.opts.Printf(
		"  - worker nodes: %q\n",
		helpers.MapToInternalIP(r.opts.ClusterInfo.NodesByType(machine.TypeWorker)),
	)
}

func (r *rotator) fetchCurrentCA(ctx context.Context) error {
	r.opts.Printf("> Current HeimdallOS API CA:\n")

	firstNode := append(
		r.opts.ClusterInfo.NodesByType(machine.TypeInit),
		r.opts.ClusterInfo.NodesByType(machine.TypeControlPlane)...,
	)[0]

	osRoot, err := safe.StateGetByID[*secretsres.OSRoot](client.WithNode(ctx, firstNode.InternalIP.String()), r.opts.CurrentClient.State(), secretsres.OSRootID)
	if err != nil {
		return fmt.Errorf("error fetching existing HeimdallOS API CA: %w", err)
	}

	r.currentCA = osRoot.TypedSpec().IssuingCA.Crt

	return helpers.PrintCASummary(r.opts.Printf, r.currentCA)
}

func (r *rotator) prepareNewCA() error {
	if r.opts.NewTalosCA == nil {
		if err := r.generateNewCA(); err != nil {
			return err
		}
	}

	if err := r.inspectNewCA(); err != nil {
		return err
	}

	if err := r.printNewCA(); err != nil {
		return err
	}

	return r.saveNewCA()
}

func (r *rotator) generateNewCA() error {
	currentCA, err := (&x509.PEMEncodedCertificate{Crt: r.currentCA}).GetCert()
	if err != nil {
		return fmt.Errorf("error parsing existing HeimdallOS API CA: %w", err)
	}

	keyTypeOpts, err := secrets.RotationKeyTypeOptions(currentCA, r.opts.PQC)
	if err != nil {
		return fmt.Errorf("error determining key type of existing HeimdallOS API CA: %w", err)
	}

	newCA, err := secrets.NewTalosCA(time.Now(), config.TalosVersionCurrent, keyTypeOpts...)
	if err != nil {
		return fmt.Errorf("error generating new HeimdallOS API CA: %w", err)
	}

	r.opts.NewTalosCA = x509.NewCertificateAndKeyFromCertificateAuthority(newCA)

	return nil
}

func (r *rotator) inspectNewCA() error {
	newCA, err := (&x509.PEMEncodedCertificate{Crt: r.opts.NewTalosCA.Crt}).GetCert()
	if err != nil {
		return fmt.Errorf("error parsing new HeimdallOS API CA: %w", err)
	}

	r.requirePQCSupport = secrets.IsPQC(newCA)

	return nil
}

func (r *rotator) printNewCA() error {
	r.opts.Printf("> New HeimdallOS API CA:\n")

	return helpers.PrintCASummary(r.opts.Printf, r.opts.NewTalosCA.Crt)
}

func (r *rotator) saveNewCA() error {
	if r.opts.SaveNewCA == nil || r.opts.DryRun {
		return nil
	}

	if err := r.opts.SaveNewCA(r.opts.NewTalosCA.Crt); err != nil {
		return fmt.Errorf("error saving the certificate of the new HeimdallOS API CA: %w", err)
	}

	return nil
}

func (r *rotator) generateClients(ctx context.Context) error {
	r.opts.Printf("> Generating new talosconfig...\n")

	newBundle := &secrets.Bundle{
		Clock: secrets.NewFixedClock(time.Now()),
		Certs: &secrets.Certs{
			OS: r.opts.NewTalosCA,
		},
	}

	cert, err := newBundle.GenerateTalosAPIClientCertificate(role.MakeSet(role.Admin))
	if err != nil {
		return fmt.Errorf("error generating new talosconfig: %w", err)
	}

	// using a new client cert, and both server CAs, so it works before, during and after the switch to the new CA
	r.intermediateTalosconfig = clientconfig.NewConfig(r.opts.ContextName, r.opts.Endpoints, pemutils.Join(r.currentCA, r.opts.NewTalosCA.Crt), cert)

	// using new server CA and a new client cert
	r.newTalosconfig = clientconfig.NewConfig(r.opts.ContextName, r.opts.Endpoints, r.opts.NewTalosCA.Crt, cert)

	// the talosconfig carries an admin client key, so it is only written to the
	// output file and never printed

	r.intermediateClient, err = client.New(
		ctx,
		client.WithConfig(r.intermediateTalosconfig),
	)
	if err != nil {
		return fmt.Errorf("error creating intermediate client: %w", err)
	}

	r.newClient, err = client.New(
		ctx,
		client.WithConfig(r.newTalosconfig),
	)
	if err != nil {
		return fmt.Errorf("error creating new client: %w", err)
	}

	return nil
}

func (r *rotator) verifyConnectivity(ctx context.Context, c *client.Client, label string) error {
	r.opts.Printf("> Verifying connectivity with %s:\n", label)

	for _, node := range r.opts.ClusterInfo.Nodes() {
		if r.opts.DryRun {
			r.opts.Printf("  - %s: OK (dry-run)\n", node.InternalIP)

			continue
		}

		var resp *machineapi.VersionResponse

		if err := retry.Constant(10*time.Second, retry.WithUnits(100*time.Millisecond), retry.WithErrorLogging(true)).RetryWithContext(ctx, func(ctx context.Context) error {
			nodeCtx := client.WithNode(ctx, node.InternalIP.String())

			var respErr error

			resp, respErr = c.Version(nodeCtx)
			if respErr != nil {
				if client.StatusCode(respErr) == codes.Unavailable {
					return retry.ExpectedError(respErr)
				}

				return respErr
			}

			return nil
		}); err != nil {
			return fmt.Errorf("error calling version API on node %s: %w", node.InternalIP, err)
		}

		tag := resp.Messages[0].Version.GetTag()

		if r.requirePQCSupport {
			contract, err := config.ParseContractFromVersion(tag)
			if err != nil {
				return fmt.Errorf("error parsing version of node %s: %w", node.InternalIP, err)
			}

			if !contract.PQCSupported() {
				return fmt.Errorf("node %s runs Talos %s, which doesn't support a post-quantum (ML-DSA) HeimdallOS API CA, Talos v1.15+ is required", node.InternalIP, tag)
			}
		}

		r.opts.Printf("  - %s: OK (version %s)\n", node.InternalIP, tag)
	}

	return nil
}

func (r *rotator) addNewCAAccepted(ctx context.Context) error {
	r.opts.Printf("> Adding new HeimdallOS API CA as accepted...\n")

	if err := r.patchAllNodes(ctx, r.opts.CurrentClient,
		func(_ string, _ machine.Type, config *v1alpha1.Config) error {
			config.MachineConfig.MachineAcceptedCAs = append(
				config.MachineConfig.MachineAcceptedCAs,
				&x509.PEMEncodedCertificate{
					Crt: r.opts.NewTalosCA.Crt,
				},
			)

			return nil
		}); err != nil {
		return fmt.Errorf("error patching all machine configs: %w", err)
	}

	return nil
}

// saveTalosconfig hands out the talosconfig as soon as every node accepts its client certificate.
//
// The current talosconfig does not trust the new CA, so it stops working when the nodes switch.
func (r *rotator) saveTalosconfig() error {
	if r.opts.SaveTalosconfig == nil || r.opts.DryRun {
		return nil
	}

	if err := r.opts.SaveTalosconfig(r.intermediateTalosconfig); err != nil {
		return fmt.Errorf("error saving the new talosconfig, the nodes still use the old HeimdallOS API CA: %w", err)
	}

	return nil
}

func (r *rotator) waitBeforeSwitch(ctx context.Context) error {
	if r.opts.WaitBeforeSwitch <= 0 {
		return nil
	}

	if r.opts.DryRun {
		r.opts.Printf("> Waiting %s before switching to the new HeimdallOS API CA: skipped (dry-run)\n", r.opts.WaitBeforeSwitch)

		return nil
	}

	r.opts.Printf("> Waiting %s before switching to the new HeimdallOS API CA...\n", r.opts.WaitBeforeSwitch)

	select {
	case <-ctx.Done():
		return fmt.Errorf("interrupted before switching to the new HeimdallOS API CA, the nodes still use the old one: %w", ctx.Err())
	case <-time.After(r.opts.WaitBeforeSwitch):
		return nil
	}
}

func (r *rotator) swapCAs(ctx context.Context) error {
	r.opts.Printf("> Making new HeimdallOS API CA the issuing CA, old HeimdallOS API CA the accepted CA...\n")

	if err := r.patchAllNodes(ctx, r.intermediateClient,
		func(_ string, machineType machine.Type, config *v1alpha1.Config) error {
			config.MachineConfig.MachineAcceptedCAs = append(
				config.MachineConfig.MachineAcceptedCAs,
				&x509.PEMEncodedCertificate{
					Crt: r.currentCA,
				},
			)
			config.MachineConfig.MachineAcceptedCAs = slices.DeleteFunc(config.Machine().Security().AcceptedCAs(), func(ca *x509.PEMEncodedCertificate) bool {
				return bytes.Equal(ca.Crt, r.opts.NewTalosCA.Crt)
			})

			if machineType.IsControlPlane() {
				config.MachineConfig.MachineCA = r.opts.NewTalosCA
			} else {
				config.MachineConfig.MachineCA = &x509.PEMEncodedCertificateAndKey{
					Crt: r.opts.NewTalosCA.Crt,
				}
			}

			return nil
		}); err != nil {
		return fmt.Errorf("error patching all machine configs: %w", err)
	}

	return nil
}

func (r *rotator) dropOldCA(ctx context.Context) error {
	r.opts.Printf("> Removing old HeimdallOS API CA from the accepted CAs...\n")

	if err := r.patchAllNodes(ctx, r.newClient,
		func(nodeIP string, _ machine.Type, config *v1alpha1.Config) error {
			r.otherCAs.Record(nodeIP, config.Machine().Security().AcceptedCAs(), r.currentCA, r.opts.NewTalosCA.Crt)

			config.MachineConfig.MachineAcceptedCAs = slices.DeleteFunc(config.Machine().Security().AcceptedCAs(), func(ca *x509.PEMEncodedCertificate) bool {
				// the new CA is the issuing CA of the node by now, so it is accepted without being on this list
				return r.opts.RemoveOtherCAs || bytes.Equal(ca.Crt, r.currentCA)
			})

			return nil
		}); err != nil {
		return fmt.Errorf("error patching all machine configs: %w", err)
	}

	return nil
}

// reportOtherCAs lists the other CAs, which were recorded while the old CA was removed.
func (r *rotator) reportOtherCAs(ctx context.Context) error {
	if r.opts.DryRun {
		if err := r.otherCAs.Fetch(ctx, r.opts.CurrentClient, r.opts.ClusterInfo.Nodes(),
			func(provider config.Provider) []*x509.PEMEncodedCertificate {
				return provider.Machine().Security().AcceptedCAs()
			},
			r.currentCA, r.opts.NewTalosCA.Crt,
		); err != nil {
			return err
		}
	}

	r.otherCAs.Print(r.opts.Printf, r.opts.RemoveOtherCAs, r.opts.DryRun)

	return nil
}

func (r *rotator) patchAllNodes(ctx context.Context, c *client.Client, patchFunc func(nodeIP string, machineType machine.Type, config *v1alpha1.Config) error) error {
	for _, machineType := range []machine.Type{machine.TypeInit, machine.TypeControlPlane, machine.TypeWorker} {
		for _, node := range r.opts.ClusterInfo.NodesByType(machineType) {
			if r.opts.DryRun {
				r.opts.Printf("  - %s: skipped (dry-run)\n", node.InternalIP)

				continue
			}

			if err := helpers.PatchNodeConfig(ctx, c, node.InternalIP.String(), r.opts.EncoderOption, func(provider config.Provider) (config.Provider, error) {
				return provider.PatchV1Alpha1(func(c *v1alpha1.Config) error {
					return patchFunc(node.InternalIP.String(), machineType, c)
				})
			}); err != nil {
				return fmt.Errorf("error patching node %s: %w", node.InternalIP, err)
			}

			r.opts.Printf("  - %s: OK\n", node.InternalIP)
		}
	}

	return nil
}
