// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package nodeapi

import (
	"bytes"
	"context"
	"crypto/tls"
	stdx509 "crypto/x509"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/cosi-project/runtime/pkg/safe"
	"github.com/cosi-project/runtime/pkg/state"
	"github.com/siderolabs/crypto/x509"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/siderolabs/talos/pkg/machinery/resources/secrets"
)

// servingCertValidity is how long the certificate for kube-apiserver is valid; it is issued
// again well before it expires and whenever the cluster CA changes.
const (
	servingCertValidity = 90 * 24 * time.Hour
	servingCertRenewal  = 30 * 24 * time.Hour
)

// credentials reads the certificates and the kubeconfig of the node from COSI state on demand,
// so that rotated certificates are picked up without a restart.
type credentials struct {
	st state.State

	mu sync.Mutex
	// serving is the certificate for kube-apiserver, and the CA certificate it was issued by.
	serving     *tls.Certificate
	servingCA   []byte
	kubeconfig  string
	kubeClients kubernetes.Interface
}

func poolOf(certs []*x509.PEMEncodedCertificate) *stdx509.CertPool {
	pool := stdx509.NewCertPool()

	for _, c := range certs {
		if c != nil {
			pool.AppendCertsFromPEM(c.Crt)
		}
	}

	return pool
}

// nodeTLS is the TLS configuration for other nodes and node API clients: the certificate apid
// serves, and client certificates of the machine CA.
func (c *credentials) nodeTLS(ctx context.Context) (*tls.Config, error) {
	api, err := safe.StateGetByID[*secrets.API](ctx, c.st, secrets.APIID)
	if err != nil {
		return nil, fmt.Errorf("the node API certificates are not ready: %w", err)
	}

	spec := api.TypedSpec()

	if spec.Server == nil {
		return nil, errors.New("the node API server certificate is not ready")
	}

	cert, err := tls.X509KeyPair(spec.Server.Crt, spec.Server.Key)
	if err != nil {
		return nil, fmt.Errorf("the node API server certificate is invalid: %w", err)
	}

	return &tls.Config{
		MinVersion:   tls.VersionTLS12,
		Certificates: []tls.Certificate{cert},
		ClientAuth:   tls.RequireAndVerifyClientCert,
		ClientCAs:    poolOf(spec.AcceptedCAs),
		NextProtos:   []string{"h2", "http/1.1"},
	}, nil
}

// forwardTLS is the TLS configuration a control plane uses to reach nodeapi on another node:
// the impersonator client certificate apid uses to forward requests.
func (c *credentials) forwardTLS(ctx context.Context) (*tls.Config, error) {
	api, err := safe.StateGetByID[*secrets.API](ctx, c.st, secrets.APIID)
	if err != nil {
		return nil, fmt.Errorf("the node API certificates are not ready: %w", err)
	}

	spec := api.TypedSpec()

	if spec.Client == nil {
		return nil, errors.New("this node has no client certificate to reach other nodes; only control plane nodes forward requests")
	}

	cert, err := tls.X509KeyPair(spec.Client.Crt, spec.Client.Key)
	if err != nil {
		return nil, fmt.Errorf("the node API client certificate is invalid: %w", err)
	}

	return &tls.Config{
		MinVersion:   tls.VersionTLS12,
		Certificates: []tls.Certificate{cert},
		RootCAs:      poolOf(spec.AcceptedCAs),
	}, nil
}

// kubernetesRoot returns the Kubernetes CAs, which only control plane nodes hold with their keys.
func (c *credentials) kubernetesRoot(ctx context.Context) (*secrets.KubernetesRootSpec, error) {
	root, err := safe.StateGetByID[*secrets.KubernetesRoot](ctx, c.st, secrets.KubernetesRootID)
	if err != nil {
		if state.IsNotFoundError(err) {
			return nil, errors.New("this node is not a control plane node, so it does not serve the cluster API")
		}

		return nil, err
	}

	spec := root.TypedSpec()

	if spec.IssuingCA == nil || len(spec.IssuingCA.Key) == 0 {
		return nil, errors.New("this node holds no key of the cluster CA, so it does not serve the cluster API")
	}
	if len(spec.IssuingCA.Crt) == 0 {
		return nil, errors.New("the cluster CA certificate is empty; the cluster may not be fully bootstrapped yet")
	}

	return spec, nil
}

// aggregatorCAs returns the CA pool used to verify the front-proxy client certificate.
//
// It first tries AcceptedAggregatorCAs and AggregatorCA from KubernetesRootSpec. When those
// are empty (older Talos providers do not populate them), it falls back to reading
// "requestheader-client-ca-file" from the kube-system/extension-apiserver-authentication
// ConfigMap, which kube-apiserver always writes and keeps up to date.
func (c *credentials) aggregatorCAs(ctx context.Context, root *secrets.KubernetesRootSpec) (*stdx509.CertPool, error) {
	var certs []*x509.PEMEncodedCertificate

	certs = append(certs, root.AcceptedAggregatorCAs...)
	if root.AggregatorCA != nil && len(root.AggregatorCA.Crt) > 0 {
		certs = append(certs, &x509.PEMEncodedCertificate{Crt: root.AggregatorCA.Crt})
	}

	if len(certs) > 0 {
		return poolOf(certs), nil
	}

	// Fallback: read from the ConfigMap kube-apiserver writes on every control plane node.
	kube, err := c.kube(ctx)
	if err != nil {
		return nil, fmt.Errorf("AggregatorCA is not set and the Kubernetes client is not available: %w", err)
	}

	cm, err := kube.CoreV1().ConfigMaps("kube-system").Get(ctx, "extension-apiserver-authentication", metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("AggregatorCA is not set and reading extension-apiserver-authentication failed: %w", err)
	}

	pem, ok := cm.Data["requestheader-client-ca-file"]
	if !ok || pem == "" {
		return nil, errors.New("AggregatorCA is not set and requestheader-client-ca-file is missing from extension-apiserver-authentication")
	}

	pool := stdx509.NewCertPool()
	if !pool.AppendCertsFromPEM([]byte(pem)) {
		return nil, errors.New("requestheader-client-ca-file from extension-apiserver-authentication contains no valid certificates")
	}

	return pool, nil
}

// aggregatedTLS is the TLS configuration for kube-apiserver: a certificate of the cluster CA for
// the name nodeapi.kube-system.svc, and the front-proxy CA for client certificates. A client
// without a certificate may still connect and authenticate with a bearer token.
func (c *credentials) aggregatedTLS(ctx context.Context) (*tls.Config, error) {
	root, err := c.kubernetesRoot(ctx)
	if err != nil {
		return nil, err
	}

	cert, err := c.servingCertificate(root.IssuingCA)
	if err != nil {
		return nil, err
	}

	clientCAs, err := c.aggregatorCAs(ctx, root)
	if err != nil {
		return nil, err
	}

	return &tls.Config{
		MinVersion:   tls.VersionTLS12,
		Certificates: []tls.Certificate{*cert},
		ClientAuth:   tls.VerifyClientCertIfGiven,
		ClientCAs:    clientCAs,
		NextProtos:   []string{"h2", "http/1.1"},
	}, nil
}

func (c *credentials) servingCertificate(ca *x509.PEMEncodedCertificateAndKey) (*tls.Certificate, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.serving != nil && bytes.Equal(c.servingCA, ca.Crt) &&
		!time.Now().Before(c.serving.Leaf.NotBefore) &&
		time.Until(c.serving.Leaf.NotAfter) > servingCertRenewal {
		return c.serving, nil
	}

	authority, err := x509.NewCertificateAuthorityFromCertificateAndKey(ca)
	if err != nil {
		return nil, fmt.Errorf("failed to load the cluster CA: %w", err)
	}

	keyPair, err := x509.NewKeyPair(authority,
		x509.CommonName(AggregatedServerName),
		x509.DNSNames([]string{AggregatedServerName}),
		x509.NotAfter(time.Now().Add(servingCertValidity)),
		x509.KeyUsage(stdx509.KeyUsageDigitalSignature),
		x509.ExtKeyUsage([]stdx509.ExtKeyUsage{stdx509.ExtKeyUsageServerAuth}),
	)
	if err != nil {
		return nil, fmt.Errorf("failed to issue the serving certificate for kube-apiserver: %w", err)
	}

	pem := x509.NewCertificateAndKeyFromKeyPair(keyPair)

	cert, err := tls.X509KeyPair(pem.Crt, pem.Key)
	if err != nil {
		return nil, fmt.Errorf("loading the serving certificate for kube-apiserver: %w", err)
	}

	c.serving = &cert
	c.servingCA = ca.Crt

	return c.serving, nil
}

// kube returns a client of the cluster API with the admin kubeconfig machined uses on control
// plane nodes. It reaches kube-apiserver on the same node.
func (c *credentials) kube(ctx context.Context) (kubernetes.Interface, error) {
	kubeconfig, err := c.adminKubeconfig(ctx)
	if err != nil {
		return nil, err
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if c.kubeClients != nil && c.kubeconfig == kubeconfig {
		return c.kubeClients, nil
	}

	config, err := clientcmd.RESTConfigFromKubeConfig([]byte(kubeconfig))
	if err != nil {
		return nil, fmt.Errorf("the admin kubeconfig of the node is invalid: %w", err)
	}

	config.Timeout = 30 * time.Second
	config.UserAgent = "heimdall-nodeapi"

	client, err := kubernetes.NewForConfig(config)
	if err != nil {
		return nil, fmt.Errorf("creating the Kubernetes client: %w", err)
	}

	c.kubeconfig = kubeconfig
	c.kubeClients = client

	return client, nil
}

// adminKubeconfig returns the admin kubeconfig of a control plane node.
func (c *credentials) adminKubeconfig(ctx context.Context) (string, error) {
	res, err := safe.StateGetByID[*secrets.Kubernetes](ctx, c.st, secrets.KubernetesID)
	if err != nil {
		return "", errUnavailable("this node has no credentials for the cluster API: %s", err)
	}

	return res.TypedSpec().LocalhostAdminKubeconfig, nil
}

// caBundle is the cluster CA certificates kube-apiserver checks the serving certificate with.
// It returns nil if the issuing CA certificate is not yet available; callers must treat nil as
// "not ready" and must not apply an empty caBundle to the APIService (Kubernetes rejects it).
func caBundle(root *secrets.KubernetesRootSpec) []byte {
	if root.IssuingCA == nil || len(root.IssuingCA.Crt) == 0 {
		return nil
	}

	var bundle []byte

	bundle = append(bundle, root.IssuingCA.Crt...)

	for _, ca := range root.AcceptedCAs {
		if ca != nil && len(ca.Crt) > 0 && !bytes.Contains(bundle, ca.Crt) {
			bundle = append(bundle, ca.Crt...)
		}
	}

	return bundle
}
