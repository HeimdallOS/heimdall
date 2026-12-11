// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package secrets

import (
	"context"
	stdlibx509 "crypto/x509"
	"fmt"
	"net/netip"
	"time"

	"github.com/cosi-project/runtime/pkg/controller"
	"github.com/cosi-project/runtime/pkg/safe"
	"github.com/cosi-project/runtime/pkg/state"
	"github.com/siderolabs/crypto/x509"
	"github.com/siderolabs/gen/optional"
	"go.uber.org/zap"

	"github.com/siderolabs/talos/pkg/machinery/resources/config"
	"github.com/siderolabs/talos/pkg/machinery/resources/secrets"
	timeresource "github.com/siderolabs/talos/pkg/machinery/resources/time"
	"github.com/siderolabs/talos/pkg/machinery/resources/v1alpha1"
)

// DiscoveryServiceController issues the certificate of the discovery service that runs on
// control plane nodes.
//
// The certificate is signed by the machine CA, which every node of the cluster already
// trusts, so nodes can verify the in-cluster discovery service without extra configuration.
// It is valid for the names and addresses of the node, as in the certificate of the
// machine API, and for the host of the cluster endpoint, which is the default address of
// the in-cluster discovery service.
type DiscoveryServiceController struct{}

// Name implements controller.Controller interface.
func (ctrl *DiscoveryServiceController) Name() string {
	return "secrets.DiscoveryServiceController"
}

// Inputs implements controller.Controller interface.
func (ctrl *DiscoveryServiceController) Inputs() []controller.Input {
	return []controller.Input{
		{
			Namespace: config.NamespaceName,
			Type:      config.MachineTypeType,
			ID:        optional.Some(config.MachineTypeID),
			Kind:      controller.InputWeak,
		},
		{
			Namespace: secrets.NamespaceName,
			Type:      secrets.OSRootType,
			ID:        optional.Some(secrets.OSRootID),
			Kind:      controller.InputWeak,
		},
		{
			Namespace: secrets.NamespaceName,
			Type:      secrets.CertSANType,
			ID:        optional.Some(secrets.CertSANAPIID),
			Kind:      controller.InputWeak,
		},
		{
			Namespace: secrets.NamespaceName,
			Type:      secrets.KubernetesRootType,
			ID:        optional.Some(secrets.KubernetesRootID),
			Kind:      controller.InputWeak,
		},
		// The time status is not read, but a change in it (time sync or a time jump)
		// triggers a reconcile, which issues a certificate valid from the correct time.
		{
			Namespace: v1alpha1.NamespaceName,
			Type:      timeresource.StatusType,
			ID:        optional.Some(timeresource.StatusID),
			Kind:      controller.InputWeak,
		},
	}
}

// Outputs implements controller.Controller interface.
func (ctrl *DiscoveryServiceController) Outputs() []controller.Output {
	return []controller.Output{
		{
			Type: secrets.DiscoveryServiceType,
			Kind: controller.OutputExclusive,
		},
	}
}

// Run implements controller.Controller interface.
func (ctrl *DiscoveryServiceController) Run(ctx context.Context, r controller.Runtime, logger *zap.Logger) error {
	// Renew the certificate when half of its validity has passed.
	refreshTicker := time.NewTicker(x509.DefaultCertificateValidityDuration / 2)
	defer refreshTicker.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-r.EventCh():
		case <-refreshTicker.C:
		}

		if err := ctrl.reconcile(ctx, r, logger); err != nil {
			return err
		}

		r.ResetRestartBackoff()
	}
}

func (ctrl *DiscoveryServiceController) reconcile(ctx context.Context, r controller.Runtime, logger *zap.Logger) error {
	machineType, err := safe.ReaderGetByID[*config.MachineType](ctx, r, config.MachineTypeID)
	if err != nil {
		if state.IsNotFoundError(err) {
			return nil
		}

		return fmt.Errorf("error getting machine type: %w", err)
	}

	// Only control plane nodes run the discovery service and hold the CA key to sign its certificate.
	if !machineType.MachineType().IsControlPlane() {
		return ctrl.teardown(ctx, r)
	}

	osRoot, err := safe.ReaderGetByID[*secrets.OSRoot](ctx, r, secrets.OSRootID)
	if err != nil {
		if state.IsNotFoundError(err) {
			return ctrl.teardown(ctx, r)
		}

		return fmt.Errorf("error getting machine CA: %w", err)
	}

	if osRoot.TypedSpec().IssuingCA == nil {
		return ctrl.teardown(ctx, r)
	}

	certSANs, err := safe.ReaderGetByID[*secrets.CertSAN](ctx, r, secrets.CertSANAPIID)
	if err != nil {
		if state.IsNotFoundError(err) {
			return nil
		}

		return fmt.Errorf("error getting certificate names of the machine API: %w", err)
	}

	k8sRoot, err := safe.ReaderGetByID[*secrets.KubernetesRoot](ctx, r, secrets.KubernetesRootID)
	if err != nil {
		if state.IsNotFoundError(err) {
			return nil
		}

		return fmt.Errorf("error getting the cluster endpoint: %w", err)
	}

	sans := certSANs.TypedSpec().DeepCopy()

	if endpoint := k8sRoot.TypedSpec().Endpoint; endpoint != nil && endpoint.Hostname() != "" {
		if ip, parseErr := netip.ParseAddr(endpoint.Hostname()); parseErr == nil {
			sans.AppendIPs(ip)
		} else {
			sans.AppendDNSNames(endpoint.Hostname())
		}
	}

	sans.Sort()

	ca, err := x509.NewCertificateAuthorityFromCertificateAndKey(osRoot.TypedSpec().IssuingCA)
	if err != nil {
		return fmt.Errorf("error parsing the machine CA: %w", err)
	}

	serverCert, err := x509.NewKeyPair(
		ca,
		x509.IPAddresses(sans.StdIPs()),
		x509.DNSNames(sans.DNSNames),
		x509.CommonName(sans.FQDN),
		x509.NotAfter(time.Now().Add(x509.DefaultCertificateValidityDuration)),
		x509.KeyUsage(stdlibx509.KeyUsageDigitalSignature),
		x509.ExtKeyUsage([]stdlibx509.ExtKeyUsage{stdlibx509.ExtKeyUsageServerAuth}),
	)
	if err != nil {
		return fmt.Errorf("error issuing the discovery service certificate: %w", err)
	}

	if err = safe.WriterModify(ctx, r, secrets.NewDiscoveryService(), func(res *secrets.DiscoveryService) error {
		res.TypedSpec().AcceptedCAs = osRoot.TypedSpec().AcceptedCAs
		res.TypedSpec().Server = x509.NewCertificateAndKeyFromKeyPair(serverCert)

		return nil
	}); err != nil {
		return fmt.Errorf("error updating the discovery service certificate: %w", err)
	}

	fingerprint, _ := x509.SPKIFingerprintFromDER(serverCert.Certificate.Certificate[0]) //nolint:errcheck

	logger.Debug("issued discovery service certificate", zap.Stringer("server", fingerprint))

	return nil
}

func (ctrl *DiscoveryServiceController) teardown(ctx context.Context, r controller.Runtime) error {
	if err := r.Destroy(ctx, secrets.NewDiscoveryService().Metadata()); err != nil && !state.IsNotFoundError(err) {
		return fmt.Errorf("error removing the discovery service certificate: %w", err)
	}

	return nil
}
