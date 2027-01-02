// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package secrets

import (
	"context"
	stdlibx509 "crypto/x509"
	"errors"
	"fmt"
	"net/netip"
	"time"

	"github.com/cosi-project/runtime/pkg/controller"
	"github.com/cosi-project/runtime/pkg/safe"
	"github.com/cosi-project/runtime/pkg/state"
	"github.com/siderolabs/crypto/x509"
	"github.com/siderolabs/gen/optional"
	"go.uber.org/zap"

	"github.com/siderolabs/talos/internal/pkg/certtime"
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

// errInputsPending means that an input of the certificate does not exist yet; the
// controller waits for the next event.
var errInputsPending = errors.New("inputs are not ready")

// errNotIssuer means that this node does not issue the certificate, because it is
// not a control plane node or holds no machine CA key.
var errNotIssuer = errors.New("this node does not issue the discovery service certificate")

// reconcile issues the certificate on a control plane node and removes it from any
// other node.
func (ctrl *DiscoveryServiceController) reconcile(ctx context.Context, r controller.Runtime, logger *zap.Logger) error {
	err := ctrl.issueFromInputs(ctx, r, logger)

	switch {
	case errors.Is(err, errInputsPending):
		return nil
	case errors.Is(err, errNotIssuer):
		return ctrl.teardown(ctx, r)
	default:
		return err
	}
}

func (ctrl *DiscoveryServiceController) issueFromInputs(ctx context.Context, r controller.Runtime, logger *zap.Logger) error {
	osRoot, err := machineCA(ctx, r)
	if err != nil {
		return err
	}

	sans, err := discoveryServiceNames(ctx, r)
	if err != nil {
		return err
	}

	return ctrl.issue(ctx, r, logger, osRoot, sans)
}

// machineCA returns the machine CA of a control plane node, which signs the certificate.
func machineCA(ctx context.Context, r controller.Reader) (*secrets.OSRootSpec, error) {
	machineType, err := safe.ReaderGetByID[*config.MachineType](ctx, r, config.MachineTypeID)
	if err != nil {
		return nil, inputError("reading machine type", err)
	}

	// Only control plane nodes run the discovery service and hold the CA key to sign its certificate.
	if !machineType.MachineType().IsControlPlane() {
		return nil, errNotIssuer
	}

	osRoot, err := safe.ReaderGetByID[*secrets.OSRoot](ctx, r, secrets.OSRootID)
	if state.IsNotFoundError(err) {
		return nil, errNotIssuer
	}

	if err != nil {
		return nil, fmt.Errorf("reading machine CA: %w", err)
	}

	// Without the CA key the node cannot sign the certificate.
	if osRoot.TypedSpec().IssuingCA == nil {
		return nil, errNotIssuer
	}

	return osRoot.TypedSpec(), nil
}

// discoveryServiceNames returns the names and addresses the certificate is valid for:
// those of the machine API and the host of the cluster endpoint.
func discoveryServiceNames(ctx context.Context, r controller.Reader) (*secrets.CertSANSpec, error) {
	certSANs, err := safe.ReaderGetByID[*secrets.CertSAN](ctx, r, secrets.CertSANAPIID)
	if err != nil {
		return nil, inputError("reading certificate names of the machine API", err)
	}

	k8sRoot, err := safe.ReaderGetByID[*secrets.KubernetesRoot](ctx, r, secrets.KubernetesRootID)
	if err != nil {
		return nil, inputError("reading the cluster endpoint", err)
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

	return &sans, nil
}

// inputError turns a missing input into errInputsPending and wraps any other error.
func inputError(action string, err error) error {
	if state.IsNotFoundError(err) {
		return errInputsPending
	}

	return fmt.Errorf("%s: %w", action, err)
}

// issue signs a new server certificate with the machine CA and stores it.
func (ctrl *DiscoveryServiceController) issue(
	ctx context.Context, r controller.Runtime, logger *zap.Logger, osRoot *secrets.OSRootSpec, sans *secrets.CertSANSpec,
) error {
	ca, err := x509.NewCertificateAuthorityFromCertificateAndKey(osRoot.IssuingCA)
	if err != nil {
		return fmt.Errorf("parsing the machine CA: %w", err)
	}

	serverCert, err := x509.NewKeyPair(
		ca,
		x509.IPAddresses(sans.StdIPs()),
		x509.DNSNames(sans.DNSNames),
		x509.CommonName(sans.FQDN),
		certtime.NotBefore(),
		x509.NotAfter(time.Now().Add(x509.DefaultCertificateValidityDuration)),
		x509.KeyUsage(stdlibx509.KeyUsageDigitalSignature),
		x509.ExtKeyUsage([]stdlibx509.ExtKeyUsage{stdlibx509.ExtKeyUsageServerAuth}),
	)
	if err != nil {
		return fmt.Errorf("issuing the discovery service certificate: %w", err)
	}

	if err = safe.WriterModify(ctx, r, secrets.NewDiscoveryService(), func(res *secrets.DiscoveryService) error {
		res.TypedSpec().AcceptedCAs = osRoot.AcceptedCAs
		res.TypedSpec().Server = x509.NewCertificateAndKeyFromKeyPair(serverCert)

		return nil
	}); err != nil {
		return fmt.Errorf("updating the discovery service certificate: %w", err)
	}

	// The fingerprint only identifies the certificate in the log, so a failure to
	// compute it is logged and does not fail the reconcile.
	fingerprint, err := x509.SPKIFingerprintFromDER(serverCert.Certificate.Certificate[0])
	if err != nil {
		logger.Debug("issued discovery service certificate", zap.Error(err))

		return nil
	}

	logger.Debug("issued discovery service certificate", zap.Stringer("fingerprint", fingerprint))

	return nil
}

func (ctrl *DiscoveryServiceController) teardown(ctx context.Context, r controller.Runtime) error {
	if err := r.Destroy(ctx, secrets.NewDiscoveryService().Metadata()); err != nil && !state.IsNotFoundError(err) {
		return fmt.Errorf("removing the discovery service certificate: %w", err)
	}

	return nil
}
