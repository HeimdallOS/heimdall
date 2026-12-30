// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package metricsd

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"
)

// certificate is a certificate on disk that machined replaces before it expires.
type certificate struct {
	certFile, keyFile string

	mu       sync.Mutex
	current  *tls.Certificate
	modified time.Time
}

// get returns the certificate and loads it again when the file has changed. It keeps the previous one
// when that fails.
func (c *certificate) get(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	info, err := os.Stat(c.certFile)
	if err == nil && c.current != nil && info.ModTime().Equal(c.modified) {
		return c.current, nil
	}

	var loaded tls.Certificate

	if err == nil {
		loaded, err = tls.LoadX509KeyPair(c.certFile, c.keyFile)
	}

	switch {
	case err == nil:
		c.current, c.modified = &loaded, info.ModTime()
	case c.current == nil:
		return nil, fmt.Errorf("loading the certificate: %w", err)
	}

	return c.current, nil
}

// NewTLSConfig returns the settings for a certificate that can change on disk.
//
// With a file of client CAs, only clients with a certificate from one of them can connect.
func NewTLSConfig(certFile, keyFile, clientCAFile string) (*tls.Config, error) {
	server := &certificate{certFile: certFile, keyFile: keyFile}

	if _, err := server.get(nil); err != nil {
		return nil, err
	}

	config := &tls.Config{
		MinVersion:     tls.VersionTLS12,
		GetCertificate: server.get,
	}

	if clientCAFile == "" {
		return config, nil
	}

	clientCAs, err := os.ReadFile(clientCAFile)
	if err != nil {
		return nil, fmt.Errorf("reading the client CA: %w", err)
	}

	config.ClientAuth = tls.RequireAndVerifyClientCert
	config.ClientCAs = x509.NewCertPool()

	if !config.ClientCAs.AppendCertsFromPEM(clientCAs) {
		return nil, errors.New("the client CA has no certificate")
	}

	return config, nil
}
