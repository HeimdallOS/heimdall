// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	stdx509 "crypto/x509"
	"encoding/pem"
	"fmt"
	"net"
	"os"
	"strconv"
	"time"

	"github.com/siderolabs/crypto/x509"
	"k8s.io/client-go/tools/clientcmd"
	"k8s.io/client-go/tools/clientcmd/api"

	"github.com/siderolabs/talos/internal/app/nodeapi"
	"github.com/siderolabs/talos/pkg/machinery/role"
)

const validity = 30 * 24 * time.Hour

// authority is a certificate authority of the cluster.
type authority struct {
	ca *x509.CertificateAuthority
}

func newAuthority(name string) (*authority, error) {
	ca, err := x509.NewSelfSignedCertificateAuthority(
		x509.ECDSA(true), x509.CommonName(name), x509.Organization(name), x509.NotAfter(time.Now().Add(validity)))
	if err != nil {
		return nil, fmt.Errorf("creating the CA of %s: %w", name, err)
	}

	return &authority{ca: ca}, nil
}

func (a *authority) pair() *x509.PEMEncodedCertificateAndKey {
	return x509.NewCertificateAndKeyFromCertificateAuthority(a.ca)
}

func (a *authority) accepted() []*x509.PEMEncodedCertificate {
	return []*x509.PEMEncodedCertificate{{Crt: a.ca.CrtPEM}}
}

// issue returns a certificate for a client and for a server on this computer.
func (a *authority) issue(name string, organization ...string) (*x509.PEMEncodedCertificateAndKey, error) {
	pair, err := x509.NewKeyPair(a.ca,
		x509.CommonName(name),
		x509.Organization(organization...),
		x509.DNSNames([]string{"localhost"}),
		x509.IPAddresses([]net.IP{net.ParseIP(controlPlaneIP), net.ParseIP(workerIP)}),
		x509.NotAfter(time.Now().Add(validity)),
		x509.KeyUsage(stdx509.KeyUsageDigitalSignature),
		x509.ExtKeyUsage([]stdx509.ExtKeyUsage{stdx509.ExtKeyUsageClientAuth, stdx509.ExtKeyUsageServerAuth}),
	)
	if err != nil {
		return nil, fmt.Errorf("issuing the certificate of %s: %w", name, err)
	}

	return x509.NewCertificateAndKeyFromKeyPair(pair), nil
}

// pki has the keys that the control plane of a real cluster has.
type pki struct {
	machine, kubernetes, aggregator, etcd *authority
	// serviceAccount is the key kube-apiserver signs the tokens of service accounts with
	serviceAccount []byte
}

func newPKI() (*pki, error) {
	var (
		p   pki
		err error
	)

	for name, a := range map[string]**authority{
		"machine": &p.machine, "kubernetes": &p.kubernetes, "aggregator": &p.aggregator, "etcd": &p.etcd,
	} {
		if *a, err = newAuthority(name); err != nil {
			return nil, err
		}
	}

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("creating the key for service accounts: %w", err)
	}

	der, err := stdx509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, fmt.Errorf("encoding the key for service accounts: %w", err)
	}

	p.serviceAccount = pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der})

	return &p, nil
}

// users are the contexts of the kubeconfig and the node API role that each of them has.
var users = map[string]role.Role{"admin": role.Admin, "operator": role.Operator, "reader": role.Reader}

// kubeconfig returns a configuration with the contexts of all users, and admin as the current one.
func (p *pki) kubeconfig(url string) (*api.Config, error) {
	config := api.NewConfig()
	config.CurrentContext = "admin"

	for prefix, server := range map[string]struct {
		url string
		ca  *authority
	}{
		"":        {url, p.kubernetes},
		"direct-": {"https://" + net.JoinHostPort(controlPlaneIP, strconv.Itoa(nodeapi.Port)), p.machine},
	} {
		cluster := prefix + "mocknode"
		config.Clusters[cluster] = &api.Cluster{Server: server.url, CertificateAuthorityData: server.ca.ca.CrtPEM}

		for user, nodeRole := range users {
			organization := string(nodeRole)

			if prefix == "" {
				organization = ""

				if nodeRole == role.Admin {
					organization = "system:masters"
				}
			}

			cert, err := server.ca.issue(user, organization)
			if err != nil {
				return nil, err
			}

			config.AuthInfos[prefix+user] = &api.AuthInfo{ClientCertificateData: cert.Crt, ClientKeyData: cert.Key}
			config.Contexts[prefix+user] = &api.Context{Cluster: cluster, AuthInfo: prefix + user}
		}
	}

	return config, nil
}

func (p *pki) writeKubeconfig(path, url string) error {
	config, err := p.kubeconfig(url)
	if err != nil {
		return err
	}

	raw, err := clientcmd.Write(*config)
	if err != nil {
		return fmt.Errorf("encoding the kubeconfig: %w", err)
	}

	if err = os.WriteFile(path, raw, 0o600); err != nil {
		return fmt.Errorf("writing the kubeconfig: %w", err)
	}

	return nil
}
