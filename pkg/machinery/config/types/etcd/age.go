// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package etcd

import "strings"

const (
	ageRecipientPrefix = "age1"
	ageRecipientLength = 62

	bech32Alphabet = "qpzry9x8gf2tvdw0s3jn54khce6mua7l"
)

// validAgeRecipient reports whether the string is an age X25519 public key with a correct checksum.
//
// The checksum catches a typing error when the configuration is applied, not at the first backup.
func validAgeRecipient(recipient string) bool {
	data, ok := strings.CutPrefix(recipient, ageRecipientPrefix)
	if !ok || len(recipient) != ageRecipientLength {
		return false
	}

	// The prefix "age" goes into the checksum as the high bits of each letter, a zero and the low bits (BIP 173).
	values := []byte{'a' >> 5, 'g' >> 5, 'e' >> 5, 0, 'a' & 31, 'g' & 31, 'e' & 31}

	for _, char := range []byte(data) {
		value := strings.IndexByte(bech32Alphabet, char)
		if value < 0 {
			return false
		}

		values = append(values, byte(value))
	}

	return bech32Checksum(values) == 1
}

// bech32Checksum is the BCH code of BIP 173. It is 1 for a string that ends with its checksum.
func bech32Checksum(values []byte) uint32 {
	generator := [5]uint32{0x3b6a57b2, 0x26508e6d, 0x1ea119fa, 0x3d4233dd, 0x2a1462b3}
	checksum := uint32(1)

	for _, value := range values {
		top := checksum >> 25
		checksum = (checksum&0x1ffffff)<<5 ^ uint32(value)

		for i, term := range generator {
			if top>>i&1 == 1 {
				checksum ^= term
			}
		}
	}

	return checksum
}
