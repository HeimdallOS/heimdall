// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package helpers

import (
	"crypto/sha256"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"strings"
	"time"
)

// CASummary describes a CA certificate for the rotate-ca output: its subject,
// key algorithm, SHA-256 fingerprint and validity period.
//
// It takes only the certificate. The rotation output ends up in terminal
// scrollback, CI logs and screen recordings, and the private key of an issuing
// CA lets anyone who reads it mint administrator certificates for the cluster,
// so the key is never part of what rotate-ca prints.
//
// The fingerprint uses the format of `openssl x509 -noout -fingerprint -sha256`,
// so that an operator can compare it with a certificate file.
func CASummary(crtPEM []byte) ([]string, error) {
	block, _ := pem.Decode(crtPEM)
	if block == nil {
		return nil, errors.New("decoding CA certificate: no PEM data found")
	}

	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("parsing CA certificate: %w", err)
	}

	subject := cert.Subject.String()
	if subject == "" {
		subject = "(empty)"
	}

	return []string{
		"subject:     " + subject,
		"key:         " + cert.PublicKeyAlgorithm.String() + " (the private key is not shown)",
		"fingerprint: SHA256:" + fingerprint(cert.Raw),
		"valid:       " + cert.NotBefore.UTC().Format(time.DateOnly) + " to " + cert.NotAfter.UTC().Format(time.DateOnly),
	}, nil
}

// PrintCASummary prints the [CASummary] of a CA certificate, each line indented by two spaces.
func PrintCASummary(printf func(format string, args ...any), crtPEM []byte) error {
	lines, err := CASummary(crtPEM)
	if err != nil {
		return err
	}

	for _, line := range lines {
		printf("  %s\n", line)
	}

	return nil
}

func fingerprint(der []byte) string {
	sum := sha256.Sum256(der)

	return strings.ReplaceAll(fmt.Sprintf("% X", sum), " ", ":")
}
