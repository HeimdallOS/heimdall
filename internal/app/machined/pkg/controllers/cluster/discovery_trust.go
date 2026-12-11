// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package cluster

import (
	"bytes"
	"crypto/x509"

	cryptox509 "github.com/siderolabs/crypto/x509"
)

// machineCAsPEM joins the accepted machine CAs into one PEM bundle.
//
// The bundle is part of the client spec, so a rotation of the machine CA recreates the
// discovery clients with the new trust.
func machineCAsPEM(cas []*cryptox509.PEMEncodedCertificate) []byte {
	var buf bytes.Buffer

	for _, ca := range cas {
		if ca == nil {
			continue
		}

		buf.Write(ca.Crt)

		if len(ca.Crt) > 0 && ca.Crt[len(ca.Crt)-1] != '\n' {
			buf.WriteByte('\n')
		}
	}

	return buf.Bytes()
}

// discoveryRootCAs returns the pool that a discovery client verifies the server with.
//
// It starts from base, the roots that the node trusts for any TLS connection (nil means
// the system roots), and adds the machine CAs. A discovery service that runs on the
// control plane presents a certificate issued from the machine CA, so every node of the
// cluster trusts it without extra configuration. The base pool is cloned, never modified.
func discoveryRootCAs(base *x509.CertPool, machineCAs []byte) *x509.CertPool {
	if len(machineCAs) == 0 {
		return base
	}

	var pool *x509.CertPool

	if base != nil {
		pool = base.Clone()
	} else if systemPool, err := x509.SystemCertPool(); err == nil && systemPool != nil {
		pool = systemPool
	} else {
		pool = x509.NewCertPool()
	}

	pool.AppendCertsFromPEM(machineCAs)

	return pool
}
