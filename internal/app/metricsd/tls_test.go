// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package metricsd_test

import (
	"crypto/tls"
	stdlibx509 "crypto/x509"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/siderolabs/crypto/x509"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siderolabs/talos/internal/app/metricsd"
)

const serverName = "metricsd"

func newCA(t *testing.T) *x509.CertificateAuthority {
	t.Helper()

	ca, err := x509.NewSelfSignedCertificateAuthority(x509.ECDSA(true))
	require.NoError(t, err)

	return ca
}

func pool(t *testing.T, ca *x509.CertificateAuthority) *stdlibx509.CertPool {
	t.Helper()

	result := stdlibx509.NewCertPool()
	require.True(t, result.AppendCertsFromPEM(ca.CrtPEM))

	return result
}

func issue(t *testing.T, ca *x509.CertificateAuthority, usage stdlibx509.ExtKeyUsage) *x509.PEMEncodedCertificateAndKey {
	t.Helper()

	pair, err := x509.NewKeyPair(ca, x509.DNSNames([]string{serverName}), x509.CommonName(serverName),
		x509.NotAfter(time.Now().Add(time.Hour)), x509.ExtKeyUsage([]stdlibx509.ExtKeyUsage{usage}))
	require.NoError(t, err)

	return x509.NewCertificateAndKeyFromKeyPair(pair)
}

type files struct{ cert, key, clientCA string }

// write replaces the pair as machined does and gives it a time of its own, whatever the resolution of
// the file system is.
func (f files) write(t *testing.T, pair *x509.PEMEncodedCertificateAndKey, modified time.Time) {
	t.Helper()

	require.NoError(t, os.WriteFile(f.key, pair.Key, 0o600))
	require.NoError(t, os.WriteFile(f.cert, pair.Crt, 0o600))
	require.NoError(t, os.Chtimes(f.cert, modified, modified))
}

func newFiles(t *testing.T) files {
	t.Helper()

	dir := t.TempDir()

	return files{cert: filepath.Join(dir, "tls.crt"), key: filepath.Join(dir, "tls.key"), clientCA: filepath.Join(dir, "client-ca.crt")}
}

func TestTLSRenewal(t *testing.T) {
	first, second := newCA(t), newCA(t)
	f := newFiles(t)
	now := time.Now()

	_, err := metricsd.NewTLSConfig(f.cert, f.key, "")
	require.Error(t, err, "a missing certificate must not be ignored")

	f.write(t, issue(t, first, stdlibx509.ExtKeyUsageServerAuth), now.Add(-time.Minute))

	config, err := metricsd.NewTLSConfig(f.cert, f.key, "")
	require.NoError(t, err)

	address := startServer(t, "127.0.0.1:0", config, "127.0.0.0/8")

	check := func(ca *x509.CertificateAuthority) {
		t.Helper()

		status, body, err := get(t, "https://"+address+"/metrics", &tls.Config{RootCAs: pool(t, ca), ServerName: serverName})
		require.NoError(t, err)
		assert.Equal(t, http.StatusOK, status)
		assert.Contains(t, body, "\nnode_load1 0.52\n")
	}

	check(first)

	// the address is not in the certificate
	_, _, err = get(t, "https://"+address+"/metrics", &tls.Config{RootCAs: pool(t, first)})
	require.Error(t, err)

	// plain HTTP gets no metrics
	status, body, err := get(t, "http://"+address+"/metrics", nil)
	require.NoError(t, err)
	assert.Equal(t, http.StatusBadRequest, status)
	assert.NotContains(t, body, "node_")

	// a key that does not fit yet, between the two renames of machined
	renewed := issue(t, second, stdlibx509.ExtKeyUsageServerAuth)
	require.NoError(t, os.WriteFile(f.key, renewed.Key, 0o600))
	check(first)

	// a broken pair does not take the endpoint down
	require.NoError(t, os.WriteFile(f.cert, []byte("broken"), 0o600))
	check(first)

	f.write(t, renewed, now)
	check(second)
}

func TestTLSClientCertificate(t *testing.T) {
	serverCA, clientCA := newCA(t), newCA(t)
	f := newFiles(t)

	f.write(t, issue(t, serverCA, stdlibx509.ExtKeyUsageServerAuth), time.Now())
	require.NoError(t, os.WriteFile(f.clientCA, nil, 0o600))

	_, err := metricsd.NewTLSConfig(f.cert, f.key, f.clientCA)
	require.Error(t, err, "an empty client CA must not let everybody in")

	require.NoError(t, os.WriteFile(f.clientCA, clientCA.CrtPEM, 0o600))

	config, err := metricsd.NewTLSConfig(f.cert, f.key, f.clientCA)
	require.NoError(t, err)

	address := startServer(t, "127.0.0.1:0", config, "127.0.0.0/8")

	for _, test := range []struct {
		name   string
		cert   *x509.PEMEncodedCertificateAndKey
		served bool
	}{
		{name: "right CA", cert: issue(t, clientCA, stdlibx509.ExtKeyUsageClientAuth), served: true},
		{name: "other CA", cert: issue(t, serverCA, stdlibx509.ExtKeyUsageClientAuth)},
		{name: "server certificate", cert: issue(t, clientCA, stdlibx509.ExtKeyUsageServerAuth)},
		{name: "no certificate"},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := &tls.Config{RootCAs: pool(t, serverCA), ServerName: serverName}

			if test.cert != nil {
				pair, err := tls.X509KeyPair(test.cert.Crt, test.cert.Key)
				require.NoError(t, err)

				// sent even if the server asks for another CA
				client.GetClientCertificate = func(*tls.CertificateRequestInfo) (*tls.Certificate, error) { return &pair, nil }
			}

			status, _, err := get(t, "https://"+address+"/metrics", client)

			if !test.served {
				require.Error(t, err)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, http.StatusOK, status)
		})
	}
}
