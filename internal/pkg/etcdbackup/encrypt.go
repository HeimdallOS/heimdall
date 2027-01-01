// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package etcdbackup

import (
	"fmt"
	"io"

	"filippo.io/age"
)

// Encrypt writes src to dst so that only the owners of the recipients' private keys can read it. They
// cannot tell who encrypted it, see Authenticator.
func Encrypt(dst io.Writer, src io.Reader, recipients []string) error {
	parsed := make([]age.Recipient, 0, len(recipients))

	for _, recipient := range recipients {
		r, err := age.ParseX25519Recipient(recipient)
		if err != nil {
			return fmt.Errorf("parsing age recipient %q: %w", recipient, err)
		}

		parsed = append(parsed, r)
	}

	w, err := age.Encrypt(dst, parsed...)
	if err != nil {
		return fmt.Errorf("starting age encryption: %w", err)
	}

	if _, err = io.Copy(w, src); err != nil {
		return fmt.Errorf("encrypting snapshot: %w", err)
	}

	if err = w.Close(); err != nil {
		return fmt.Errorf("finishing the encrypted snapshot: %w", err)
	}

	return nil
}
