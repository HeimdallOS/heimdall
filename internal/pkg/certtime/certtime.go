// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

// Package certtime sets when the certificates that a node issues become valid.
package certtime

import (
	"time"

	"github.com/siderolabs/crypto/x509"
)

// ClockSkew is how far behind the clock of another machine may be to accept a new certificate.
//
// It is the same as ntp.EpochLimit. If the clock of the issuing node was ahead by more than that, the node
// issues its certificates again as soon as time sync corrects the clock.
const ClockSkew = 15 * time.Minute

// NotBefore makes a certificate valid from ClockSkew ago.
func NotBefore() x509.Option {
	return x509.NotBefore(time.Now().Add(-ClockSkew))
}
