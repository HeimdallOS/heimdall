// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package talos

import (
	"errors"
	"fmt"

	"github.com/spf13/pflag"

	"github.com/siderolabs/talos/cmd/talosctl/pkg/talos/bundlecrypt"
	"github.com/siderolabs/talos/cmd/talosctl/pkg/talos/helpers"
	"github.com/siderolabs/talos/cmd/talosctl/pkg/talos/safeout"
)

// addSupportEncryptionFlags registers --encrypt-to and keeps the encryption
// flags inherited from Talos working, so that existing scripts still run.
func addSupportEncryptionFlags(flags *pflag.FlagSet) {
	flags.StringArrayVar(&supportCmdFlags.encryptTo, "encrypt-to", nil,
		"encrypt the bundle with age to this public key (age1..., ssh-ed25519 or ssh-rsa) "+
			"or to every key in this file; repeat the flag for more recipients")

	flags.StringArrayVar(&supportCmdFlags.encryptionRecipients, "encryption-recipients", nil,
		"public keys to encrypt the bundle to")
	flags.BoolVar(&supportCmdFlags.noEncryption, "no-encryption", false,
		"do not encrypt the bundle")
	flags.BoolVar(&supportCmdFlags.encryptionNoDefaultRecipients, "encryption-no-default-recipients", false,
		"do not encrypt to the default recipients")

	for name, message := range map[string]string{
		"encryption-recipients":            "use --encrypt-to",
		"no-encryption":                    "the bundle is not encrypted unless --encrypt-to is set",
		"encryption-no-default-recipients": "there are no default recipients, the bundle is encrypted only to --encrypt-to",
	} {
		if err := helpers.MarkFlagDeprecated(flags, name, message); err != nil {
			// the flags are registered just above, so this only fails after a broken
			// edit; the flag then still works, it is just not marked as deprecated
			safeout.Warningf("marking flag --%s as deprecated: %v", name, err)
		}
	}
}

// supportRecipients returns the keys the bundle is encrypted to; none means
// the bundle is written unencrypted.
func supportRecipients() ([]bundlecrypt.Recipient, error) {
	keys := append(append([]string(nil), supportCmdFlags.encryptTo...), supportCmdFlags.encryptionRecipients...)

	if supportCmdFlags.noEncryption && len(keys) > 0 {
		return nil, errors.New("--no-encryption cannot be used with --encrypt-to: drop one of them")
	}

	if supportCmdFlags.encryptionNoDefaultRecipients && len(keys) == 0 {
		return nil, errors.New("--encryption-no-default-recipients needs a recipient: pass --encrypt-to with a public key")
	}

	recipients, err := bundlecrypt.ParseRecipients(keys)
	if err != nil {
		return nil, fmt.Errorf("reading --encrypt-to: %w", err)
	}

	return recipients, nil
}

// announceSupportEncryption tells the user, before anything is collected, who
// can read the bundle.
func announceSupportEncryption(recipients []bundlecrypt.Recipient) {
	if len(recipients) == 0 {
		safeout.Warningf("the support bundle is not encrypted. It holds logs, resources and process lists " +
			"of the nodes, which can include host names, IP addresses and other details of your infrastructure. " +
			"Review it before you share it, or pass --encrypt-to with the public key of whoever should read it.")

		return
	}

	fmt.Fprintln(safeout.Stderr(), "Encrypting the support bundle to:") //nolint:errcheck

	for _, r := range recipients {
		fmt.Fprintf(safeout.Stderr(), "  - %s key from %s\n", r.Kind, r.Source) //nolint:errcheck
	}
}
