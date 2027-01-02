// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package provisioner

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/cosi-project/runtime/pkg/safe"
	"google.golang.org/grpc/codes"

	"github.com/siderolabs/talos/pkg/machinery/api/machine"
	"github.com/siderolabs/talos/pkg/machinery/client"
	clientconfig "github.com/siderolabs/talos/pkg/machinery/client/config"
	"github.com/siderolabs/talos/pkg/machinery/config/generate/secrets"
	"github.com/siderolabs/talos/pkg/machinery/resources/etcd"
	"github.com/siderolabs/talos/pkg/machinery/role"
)

const (
	// lookTimeout bounds a question to a machine; one that boots does not answer at all.
	lookTimeout = 5 * time.Second
	// callTimeout bounds a request that makes the machine work.
	callTimeout = 20 * time.Second
	// callCertificateTTL is the validity of the certificate the provisioner makes for one call.
	callCertificateTTL = time.Hour
)

// nodeAPI is what the provisioner asks of a machine.
type nodeAPI interface {
	// Membership returns the etcd membership of the machine.
	Membership(ctx context.Context, bundle *secrets.Bundle, address string) (*etcd.MembershipStatusSpec, error)
	// Bootstrap starts a new etcd cluster on the machine. A machine that has one already is no error.
	Bootstrap(ctx context.Context, bundle *secrets.Bundle, address string) error
	// Kubeconfig returns an administrator's kubeconfig from the machine, once the Kubernetes API is
	// ready at the host that the clients use.
	Kubeconfig(ctx context.Context, bundle *secrets.Bundle, address, host string) ([]byte, error)
}

// machineClient reaches the machines over the network.
type machineClient struct{}

func (machineClient) connect(ctx context.Context, bundle *secrets.Bundle, address string) (*client.Client, error) {
	certificate, err := bundle.GenerateTalosAPIClientCertificateWithTTL(role.MakeSet(role.Admin), callCertificateTTL)
	if err != nil {
		return nil, fmt.Errorf("issuing a client certificate: %w", err)
	}

	c, err := client.New(ctx, client.WithConfig(clientconfig.NewConfig("provisioner", []string{address}, bundle.Certs.OS.Crt, certificate)))
	if err != nil {
		return nil, fmt.Errorf("connecting to %s: %w", address, err)
	}

	return c, nil
}

// Membership implements nodeAPI.
func (m machineClient) Membership(ctx context.Context, bundle *secrets.Bundle, address string) (*etcd.MembershipStatusSpec, error) {
	ctx, cancel := context.WithTimeout(ctx, lookTimeout)
	defer cancel()

	c, err := m.connect(ctx, bundle, address)
	if err != nil {
		return nil, err
	}

	defer c.Close() //nolint:errcheck // the answer is there, or its error is returned

	status, err := safe.StateGetByID[*etcd.MembershipStatus](ctx, c.State(), etcd.MembershipStatusID)
	if err != nil {
		return nil, fmt.Errorf("reading the etcd membership: %w", err)
	}

	return status.TypedSpec(), nil
}

// Bootstrap implements nodeAPI.
func (m machineClient) Bootstrap(ctx context.Context, bundle *secrets.Bundle, address string) error {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()

	c, err := m.connect(ctx, bundle, address)
	if err != nil {
		return err
	}

	defer c.Close() //nolint:errcheck // the request was answered, or its error is returned

	err = c.Bootstrap(ctx, &machine.BootstrapRequest{})

	switch client.StatusCode(err) { //nolint:exhaustive // every other code is an error
	case codes.OK, codes.AlreadyExists:
		return nil
	case codes.FailedPrecondition, codes.Unavailable:
		return fmt.Errorf("%w until it can bootstrap etcd: %s", errWaiting, lastPart(err))
	default:
		return fmt.Errorf("requesting the bootstrap: %w", err)
	}
}

// Kubeconfig implements nodeAPI.
func (m machineClient) Kubeconfig(ctx context.Context, bundle *secrets.Bundle, address, host string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()

	if err := kubernetesReady(ctx, bundle.Certs.K8s.Crt, host); err != nil {
		return nil, err
	}

	c, err := m.connect(ctx, bundle, address)
	if err != nil {
		return nil, err
	}

	defer c.Close() //nolint:errcheck // the answer is there, or its error is returned

	kubeconfig, err := c.Kubeconfig(ctx)
	if err != nil {
		return nil, fmt.Errorf("requesting a kubeconfig: %w", err)
	}

	return kubeconfig, nil
}

// kubernetesReady returns nil when the Kubernetes API at host reports that it is ready, which it
// tells clients without credentials as well.
func kubernetesReady(ctx context.Context, ca []byte, host string) error {
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(ca) {
		return errors.New("the Kubernetes certificate authority is not a certificate")
	}

	transport := &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: pool}}
	defer transport.CloseIdleConnections()

	request, err := http.NewRequestWithContext(ctx, http.MethodGet, kubernetesURL(host)+"/readyz", http.NoBody)
	if err != nil {
		return fmt.Errorf("preparing the readiness request: %w", err)
	}

	response, err := (&http.Client{Transport: transport}).Do(request)
	if err != nil {
		return fmt.Errorf("%w for the Kubernetes API: %s", errWaiting, lastPart(err))
	}

	defer response.Body.Close() //nolint:errcheck // nothing is read after it

	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("%w for the Kubernetes API: it answers %s", errWaiting, response.Status)
	}

	return nil
}
