// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

// Package bundlecrypt encrypts a support bundle to the recipients the user
// names, with age (https://age-encryption.org).
//
// There are no built-in recipients. talosctl inherited from Talos a list of
// public keys of Sidero Labs staff and encrypted every bundle to it by default,
// so only that company could read a bundle, and neither its owner nor the
// HeimdallOS maintainers could open it. Now the user decides who reads a bundle:
// it is written unencrypted unless they pass a recipient.
package bundlecrypt

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"

	"filippo.io/age"
	"filippo.io/age/agessh"
)

// Recipient is one public key a bundle is encrypted to.
type Recipient struct {
	// Source is where the key came from: the command line or a file and line.
	Source string
	// Kind names the key type, for example "age" or "ssh-ed25519".
	Kind string

	recipient age.Recipient
}

// ParseRecipients reads the values of --encrypt-to.
//
// A value is either a public key, an age key ("age1...") or an SSH key
// ("ssh-ed25519 ..." or "ssh-rsa ..."), or the path to a file with one such
// key per line, in the format of `age -R`: blank lines and lines starting with
// "#" are ignored, and so the authorized_keys file of a GitHub user
// (https://github.com/<user>.keys) works as it is.
func ParseRecipients(values []string) ([]Recipient, error) {
	var recipients []Recipient

	for _, value := range values {
		parsed, err := parseValue(value)
		if err != nil {
			return nil, err
		}

		recipients = append(recipients, parsed...)
	}

	return recipients, nil
}

// Encrypt returns a writer that encrypts everything written to it to the
// recipients and writes the result to dst. The writer must be closed to flush
// the last chunk; dst is not closed.
func Encrypt(dst io.Writer, recipients []Recipient) (io.WriteCloser, error) {
	if len(recipients) == 0 {
		return nil, errors.New("encrypting the support bundle: no recipients")
	}

	ageRecipients := make([]age.Recipient, 0, len(recipients))
	for _, r := range recipients {
		ageRecipients = append(ageRecipients, r.recipient)
	}

	w, err := age.Encrypt(dst, ageRecipients...)
	if err != nil {
		return nil, fmt.Errorf("encrypting the support bundle: %w", err)
	}

	return w, nil
}

func parseValue(value string) ([]Recipient, error) {
	value = strings.TrimSpace(value)

	if looksLikeKey(value) {
		r, err := parseKey(value, "command line")
		if err != nil {
			return nil, err
		}

		return []Recipient{r}, nil
	}

	recipients, err := parseFile(value)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("--encrypt-to %q is neither a public key (age1... or ssh-...) nor an existing file", value)
	}

	return recipients, err
}

func looksLikeKey(value string) bool {
	return strings.HasPrefix(value, "age1") || strings.HasPrefix(value, "ssh-")
}

func parseFile(path string) ([]Recipient, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("opening recipients file: %w", err)
	}

	defer f.Close() //nolint:errcheck // read-only file

	var recipients []Recipient

	scanner := bufio.NewScanner(f)

	for lineNumber := 1; scanner.Scan(); lineNumber++ {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		r, err := parseKey(line, fmt.Sprintf("%s:%d", path, lineNumber))
		if err != nil {
			return nil, err
		}

		recipients = append(recipients, r)
	}

	if err = scanner.Err(); err != nil {
		return nil, fmt.Errorf("reading recipients file %s: %w", path, err)
	}

	if len(recipients) == 0 {
		return nil, fmt.Errorf("recipients file %s has no public keys", path)
	}

	return recipients, nil
}

func parseKey(key, source string) (Recipient, error) {
	if strings.HasPrefix(key, "age1") {
		r, err := age.ParseX25519Recipient(key)
		if err != nil {
			return Recipient{}, fmt.Errorf("parsing age public key from %s: %w", source, err)
		}

		return Recipient{Source: source, Kind: "age", recipient: r}, nil
	}

	r, err := agessh.ParseRecipient(key)
	if err != nil {
		return Recipient{}, fmt.Errorf("parsing SSH public key from %s: %w", source, err)
	}

	kind, _, _ := strings.Cut(key, " ")

	return Recipient{Source: source, Kind: kind, recipient: r}, nil
}
