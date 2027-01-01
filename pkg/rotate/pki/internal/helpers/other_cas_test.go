// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package helpers_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/siderolabs/crypto/x509"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siderolabs/talos/pkg/rotate/pki/internal/helpers"
)

func TestOtherCAs(t *testing.T) {
	t.Parallel()

	newCA := func() *x509.PEMEncodedCertificate {
		ca, err := x509.NewSelfSignedCertificateAuthority(x509.Organization("test"))
		require.NoError(t, err)

		return &x509.PEMEncodedCertificate{Crt: ca.CrtPEM}
	}

	fingerprint := func(ca *x509.PEMEncodedCertificate) string {
		summary, err := helpers.CASummary(ca.Crt)
		require.NoError(t, err)

		return summary[2]
	}

	currentCA, replacementCA, leftoverCA, externalCA := newCA(), newCA(), newCA(), newCA()

	for _, test := range []struct {
		name    string
		nodes   [][]*x509.PEMEncodedCertificate
		removed bool
		dryRun  bool

		expected    []string
		notExpected []string
	}{
		{
			name:  "nothing to say after a normal rotation",
			nodes: [][]*x509.PEMEncodedCertificate{{currentCA}, {currentCA, replacementCA}, nil},
		},
		{
			name: "listed with the nodes",
			// a node can have the same CA twice
			nodes: [][]*x509.PEMEncodedCertificate{{leftoverCA, currentCA, leftoverCA}, {externalCA, leftoverCA, currentCA}},
			expected: []string{
				"still accept other HeimdallOS API CAs",
				fingerprint(leftoverCA), "nodes:       10.5.0.1, 10.5.0.2\n",
				fingerprint(externalCA), "nodes:       10.5.0.2\n",
				"machine.acceptedCAs",
			},
			notExpected: []string{fingerprint(currentCA), fingerprint(replacementCA), "removed"},
		},
		{
			name:        "removed",
			nodes:       [][]*x509.PEMEncodedCertificate{{leftoverCA, currentCA}},
			removed:     true,
			expected:    []string{"Other HeimdallOS API CAs removed", fingerprint(leftoverCA)},
			notExpected: []string{"still accept", "machine.acceptedCAs"},
		},
		{
			name:        "to be removed",
			nodes:       [][]*x509.PEMEncodedCertificate{{leftoverCA, currentCA}},
			removed:     true,
			dryRun:      true,
			expected:    []string{"Other HeimdallOS API CAs to be removed", fingerprint(leftoverCA)},
			notExpected: []string{"still accept", "machine.acceptedCAs"},
		},
		{
			name:     "unreadable",
			nodes:    [][]*x509.PEMEncodedCertificate{{{Crt: []byte("not a certificate")}}},
			expected: []string{"still accept other HeimdallOS API CAs", "no PEM data found", "nodes:       10.5.0.1\n"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			var output strings.Builder

			others := helpers.OtherCAs{API: "HeimdallOS API", ConfigField: "machine.acceptedCAs"}

			for i, accepted := range test.nodes {
				others.Record(fmt.Sprintf("10.5.0.%d", i+1), accepted, currentCA.Crt, replacementCA.Crt)
			}

			others.Print(func(format string, args ...any) { fmt.Fprintf(&output, format, args...) }, test.removed, test.dryRun)

			if len(test.expected) == 0 {
				assert.Empty(t, output.String())
			}

			for _, expected := range test.expected {
				assert.Contains(t, output.String(), expected)
			}

			for _, notExpected := range test.notExpected {
				assert.NotContains(t, output.String(), notExpected)
			}
		})
	}
}

func TestOtherCAsRecord(t *testing.T) {
	t.Parallel()

	accepted := []*x509.PEMEncodedCertificate{{Crt: []byte("current")}, {Crt: []byte("leftover")}}

	var others helpers.OtherCAs

	// the second call is a retry, so it has to return the same
	for range 2 {
		assert.Equal(t, [][]byte{[]byte("leftover")}, others.Record("10.5.0.1", accepted, []byte("current"), []byte("new")))
	}
}
