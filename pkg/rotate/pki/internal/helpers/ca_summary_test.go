// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package helpers_test

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/siderolabs/crypto/x509"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siderolabs/talos/pkg/rotate/pki/internal/helpers"
)

func newCA(t *testing.T) *x509.PEMEncodedCertificateAndKey {
	t.Helper()

	ca, err := x509.NewSelfSignedCertificateAuthority(
		x509.Organization("heimdall-test"),
		x509.ECDSA(true),
		x509.NotAfter(time.Date(2036, 12, 8, 0, 0, 0, 0, time.UTC)),
	)
	require.NoError(t, err)

	return x509.NewCertificateAndKeyFromCertificateAuthority(ca)
}

func TestCASummaryNeverContainsThePrivateKey(t *testing.T) {
	t.Parallel()

	ca := newCA(t)

	var out strings.Builder

	require.NoError(t, helpers.PrintCASummary(func(format string, args ...any) {
		fmt.Fprintf(&out, format, args...)
	}, ca.Crt))

	printed := out.String()

	assert.NotContains(t, printed, "PRIVATE KEY")
	assert.NotContains(t, printed, strings.TrimSpace(string(ca.Key)))

	// the old output was the YAML encoding of the CA, which carries the PEM key in base64
	assert.NotContains(t, printed, base64.StdEncoding.EncodeToString(ca.Key)[:40])
}

func TestCASummaryDescribesTheCertificate(t *testing.T) {
	t.Parallel()

	ca := newCA(t)

	lines, err := helpers.CASummary(ca.Crt)
	require.NoError(t, err)

	block, _ := pem.Decode(ca.Crt)
	require.NotNil(t, block)

	sum := sha256.Sum256(block.Bytes)
	wantFingerprint := strings.ReplaceAll(fmt.Sprintf("% X", sum), " ", ":")

	require.Len(t, lines, 4)
	assert.Equal(t, []string{
		"subject:     O=heimdall-test",
		"key:         ECDSA (the private key is not shown)",
		"fingerprint: SHA256:" + wantFingerprint,
	}, lines[:3])
	assert.Regexp(t, `^valid:       \d{4}-\d{2}-\d{2} to 2036-12-08$`, lines[3])
}

func TestCASummaryRejectsDataThatIsNotACertificate(t *testing.T) {
	t.Parallel()

	_, err := helpers.CASummary([]byte("not a certificate"))
	assert.ErrorContains(t, err, "no PEM data found")
}
