// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package etcdbackup

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"os"
	"strings"

	"github.com/siderolabs/talos/pkg/machinery/config/config"
)

// hmacMetadata is the name under which an object has its HMAC. S3 stores it with the object, which stays
// a normal age file.
const hmacMetadata = "heimdall-hmac-sha256"

var errHMAC = errors.New("its HMAC is not valid: the object was changed or renamed, or this is not the HMAC key of the cluster that made it")

// Authenticator computes the HMAC of an encrypted snapshot. Write the whole object to it.
//
// The encryption alone does not show who made a snapshot: age needs only the public keys for it. Without
// the HMAC, anyone who can write to the bucket could put a database of their own there.
type Authenticator struct {
	hash.Hash
}

// NewAuthenticator returns an Authenticator for the object with the given key in the bucket.
//
// The HMAC covers the object key, so that nobody can pass off an old snapshot as a new one, or the
// snapshot of one cluster as that of another.
//
// To check an object by hand:
//
//	(echo "$object_key"; cat "$file") | openssl dgst -sha256 -mac HMAC -macopt "key:$hmac_key"
func NewAuthenticator(hmacKey, objectKey string) Authenticator {
	mac := hmac.New(sha256.New, []byte(hmacKey))
	mac.Write([]byte(objectKey + "\n")) // a Hash never returns an error

	return Authenticator{Hash: mac}
}

// HMAC returns the result in the form that Store.Save takes.
func (a Authenticator) HMAC() string {
	return hex.EncodeToString(a.Sum(nil))
}

func (a Authenticator) verify(expected string) error {
	if expected == "" {
		return fmt.Errorf("it has no HMAC in its metadata (%s), so no control plane node has made it", hmacMetadata)
	}

	if !hmac.Equal([]byte(strings.ToLower(expected)), []byte(a.HMAC())) {
		return errHMAC
	}

	return nil
}

// readHMACKey reads the file that holds the same text as the hmacKey file of the cluster.
func readHMACKey(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("opening the HMAC key file: %w", err)
	}

	key := strings.TrimSpace(string(data))

	if len(key) < config.EtcdBackupMinHMACKeyLength {
		return "", fmt.Errorf("the HMAC key file %q should have at least %d characters", path, config.EtcdBackupMinHMACKeyLength)
	}

	return key, nil
}
