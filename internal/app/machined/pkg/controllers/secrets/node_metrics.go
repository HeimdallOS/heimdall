// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package secrets

import (
	"context"
	stdlibx509 "crypto/x509"
	"errors"
	"fmt"
	"time"

	"github.com/cosi-project/runtime/pkg/controller"
	"github.com/cosi-project/runtime/pkg/safe"
	"github.com/cosi-project/runtime/pkg/state"
	"github.com/siderolabs/crypto/x509"
	"github.com/siderolabs/gen/optional"
	"go.uber.org/zap"

	"github.com/siderolabs/talos/pkg/grpc/gen"
	"github.com/siderolabs/talos/pkg/grpc/middleware/auth/basic"
	"github.com/siderolabs/talos/pkg/machinery/constants"
	"github.com/siderolabs/talos/pkg/machinery/resources/config"
	"github.com/siderolabs/talos/pkg/machinery/resources/k8s"
	"github.com/siderolabs/talos/pkg/machinery/resources/secrets"
	timeresource "github.com/siderolabs/talos/pkg/machinery/resources/time"
	"github.com/siderolabs/talos/pkg/machinery/resources/v1alpha1"
)

// nodeMetricsCheckInterval is how often the age of the certificate is checked. A certificate is
// replaced when half of its validity has passed, so this leaves time for many attempts.
const nodeMetricsCheckInterval = x509.DefaultCertificateValidityDuration / 24

// NodeMetricsController issues the certificate of the node metrics endpoint.
//
// The certificate is signed by the machine CA: a control plane node signs it itself, a worker asks
// trustd, as for the certificate of the machine API. It is valid for the name
// constants.MetricsdServerName only. With the addresses of the node in it, whoever steals the key from
// metricsd could pose as the machine API of the node.
type NodeMetricsController struct{}

// Name implements controller.Controller interface.
func (ctrl *NodeMetricsController) Name() string {
	return "secrets.NodeMetricsController"
}

// Inputs implements controller.Controller interface.
func (ctrl *NodeMetricsController) Inputs() []controller.Input {
	return []controller.Input{
		{
			Namespace: config.NamespaceName,
			Type:      config.MachineConfigType,
			ID:        optional.Some(config.ActiveID),
			Kind:      controller.InputWeak,
		},
		{
			Namespace: secrets.NamespaceName,
			Type:      secrets.OSRootType,
			ID:        optional.Some(secrets.OSRootID),
			Kind:      controller.InputWeak,
		},
		// a worker finds trustd at the addresses of the control plane
		{
			Namespace: k8s.ControlPlaneNamespaceName,
			Type:      k8s.EndpointType,
			Kind:      controller.InputWeak,
		},
		// The time status is not read, but a time jump triggers a reconcile, which replaces a
		// certificate that is not valid at the new time.
		{
			Namespace: v1alpha1.NamespaceName,
			Type:      timeresource.StatusType,
			ID:        optional.Some(timeresource.StatusID),
			Kind:      controller.InputWeak,
		},
	}
}

// Outputs implements controller.Controller interface.
func (ctrl *NodeMetricsController) Outputs() []controller.Output {
	return []controller.Output{
		{
			Type: secrets.NodeMetricsType,
			Kind: controller.OutputExclusive,
		},
	}
}

// Run implements controller.Controller interface.
func (ctrl *NodeMetricsController) Run(ctx context.Context, r controller.Runtime, logger *zap.Logger) error {
	ticker := time.NewTicker(nodeMetricsCheckInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-r.EventCh():
		case <-ticker.C:
		}

		if err := ctrl.reconcile(ctx, r, logger); err != nil {
			return err
		}

		r.ResetRestartBackoff()
	}
}

func (ctrl *NodeMetricsController) reconcile(ctx context.Context, r controller.Runtime, logger *zap.Logger) error {
	enabled, err := nodeMetricsTLSEnabled(ctx, r)
	if err != nil {
		return err
	}

	if !enabled {
		if err = r.Destroy(ctx, secrets.NewNodeMetrics().Metadata()); err != nil && !state.IsNotFoundError(err) {
			return fmt.Errorf("error removing the node metrics certificate: %w", err)
		}

		return nil
	}

	osRoot, err := safe.ReaderGetByID[*secrets.OSRoot](ctx, r, secrets.OSRootID)
	if state.IsNotFoundError(err) {
		return nil // the controller runs again when there is one
	}

	if err != nil {
		return fmt.Errorf("error getting the machine CA: %w", err)
	}

	// the inputs change more often than the certificate has to, and a worker needs trustd for a new one
	if keep, err := ctrl.canStay(ctx, r, osRoot.TypedSpec()); err != nil || keep {
		return err
	}

	return ctrl.renew(ctx, r, logger, osRoot.TypedSpec())
}

// canStay tells whether the current certificate is still good.
func (ctrl *NodeMetricsController) canStay(ctx context.Context, r controller.Reader, osRoot *secrets.OSRootSpec) (bool, error) {
	current, err := safe.ReaderGetByID[*secrets.NodeMetrics](ctx, r, secrets.NodeMetricsID)
	if state.IsNotFoundError(err) {
		return false, nil
	}

	if err != nil {
		return false, fmt.Errorf("error getting the node metrics certificate: %w", err)
	}

	return isFresh(current.TypedSpec().Server, osRoot.AcceptedCAs, time.Now()), nil
}

func nodeMetricsTLSEnabled(ctx context.Context, r controller.Reader) (bool, error) {
	machineConfig, err := safe.ReaderGetByID[*config.MachineConfig](ctx, r, config.ActiveID)
	if state.IsNotFoundError(err) {
		return false, nil
	}

	if err != nil {
		return false, fmt.Errorf("error getting machine config: %w", err)
	}

	metricsConfig := machineConfig.Config().NodeMetricsConfig()

	return metricsConfig != nil && metricsConfig.TLSEnabled(), nil
}

func (ctrl *NodeMetricsController) renew(ctx context.Context, r controller.Runtime, logger *zap.Logger, osRoot *secrets.OSRootSpec) error {
	server, err := ctrl.issue(ctx, r, osRoot)
	if err != nil || server == nil {
		return err
	}

	if err = safe.WriterModify(ctx, r, secrets.NewNodeMetrics(), func(res *secrets.NodeMetrics) error {
		res.TypedSpec().Server = server

		return nil
	}); err != nil {
		return fmt.Errorf("error updating the node metrics certificate: %w", err)
	}

	logger.Debug("issued the node metrics certificate")

	return nil
}

// isFresh tells whether the certificate can stay: a node trusts its CA, and less than half of its
// validity has passed.
func isFresh(server *x509.PEMEncodedCertificateAndKey, acceptedCAs []*x509.PEMEncodedCertificate, now time.Time) bool {
	if server == nil {
		return false
	}

	cert, err := server.GetCert()
	if err != nil {
		return false
	}

	if now.Before(cert.NotBefore) || now.After(cert.NotBefore.Add(cert.NotAfter.Sub(cert.NotBefore)/2)) {
		return false
	}

	roots := stdlibx509.NewCertPool()

	for _, ca := range acceptedCAs {
		roots.AppendCertsFromPEM(ca.Crt)
	}

	_, err = cert.Verify(stdlibx509.VerifyOptions{
		Roots:       roots,
		CurrentTime: now,
		KeyUsages:   []stdlibx509.ExtKeyUsage{stdlibx509.ExtKeyUsageServerAuth},
	})

	return err == nil
}

// issue returns nil if the node cannot get a certificate yet.
func (ctrl *NodeMetricsController) issue(ctx context.Context, r controller.Reader, osRoot *secrets.OSRootSpec) (*x509.PEMEncodedCertificateAndKey, error) {
	if osRoot.IssuingCA != nil {
		return signNodeMetrics(osRoot.IssuingCA)
	}

	endpointResources, err := safe.ReaderList[*k8s.Endpoint](ctx, r, k8s.NewEndpoint(k8s.ControlPlaneNamespaceName, "").Metadata())
	if err != nil {
		return nil, fmt.Errorf("error listing the control plane endpoints: %w", err)
	}

	var endpoints k8s.EndpointList

	for endpoint := range endpointResources.All() {
		endpoints = endpoints.Merge(endpoint)
	}

	if endpoints.IsEmpty() {
		return nil, nil
	}

	return requestNodeMetrics(ctx, osRoot, endpoints.Strings())
}

// signNodeMetrics signs a certificate with the key of the machine CA.
func signNodeMetrics(issuingCA *x509.PEMEncodedCertificateAndKey) (*x509.PEMEncodedCertificateAndKey, error) {
	ca, err := x509.NewCertificateAuthorityFromCertificateAndKey(issuingCA)
	if err != nil {
		return nil, fmt.Errorf("error parsing the machine CA: %w", err)
	}

	keyPair, err := x509.NewKeyPair(
		ca,
		x509.DNSNames([]string{constants.MetricsdServerName}),
		x509.CommonName(constants.MetricsdServerName),
		x509.NotAfter(time.Now().Add(x509.DefaultCertificateValidityDuration)),
		x509.KeyUsage(stdlibx509.KeyUsageDigitalSignature),
		x509.ExtKeyUsage([]stdlibx509.ExtKeyUsage{stdlibx509.ExtKeyUsageServerAuth}),
	)
	if err != nil {
		return nil, fmt.Errorf("error issuing the node metrics certificate: %w", err)
	}

	return x509.NewCertificateAndKeyFromKeyPair(keyPair), nil
}

// requestNodeMetrics lets trustd on a control plane node sign the certificate. The key does not leave the node.
func requestNodeMetrics(ctx context.Context, osRoot *secrets.OSRootSpec, endpoints []string) (*x509.PEMEncodedCertificateAndKey, error) {
	if len(osRoot.AcceptedCAs) == 0 {
		return nil, errors.New("the node has no machine CA")
	}

	var options []basic.ConnectionOption

	if osRoot.TrustdCheckExtKeyUsage {
		options = append(options, basic.WithRequiredServerExtKeyUsage(constants.TrustdServerExtKeyUsage))
	}

	trustd, err := gen.NewRemoteGenerator(osRoot.Token, endpoints, osRoot.AcceptedCAs, options...)
	if err != nil {
		return nil, fmt.Errorf("error creating the trustd client: %w", err)
	}

	defer trustd.Close() //nolint:errcheck

	// the key gets the type of the newest CA
	ca, err := osRoot.AcceptedCAs[len(osRoot.AcceptedCAs)-1].GetCert()
	if err != nil {
		return nil, fmt.Errorf("error parsing the machine CA: %w", err)
	}

	csr, server, err := x509.NewCSRAndIdentityFromCA(ca, x509.DNSNames([]string{constants.MetricsdServerName}), x509.CommonName(constants.MetricsdServerName))
	if err != nil {
		return nil, fmt.Errorf("error creating the request for the node metrics certificate: %w", err)
	}

	if _, server.Crt, err = trustd.IdentityContext(ctx, csr); err != nil {
		return nil, fmt.Errorf("error getting the node metrics certificate from trustd: %w", err)
	}

	return server, nil
}
