// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package bundlecrypt_test

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"filippo.io/age"
	"filippo.io/age/agessh"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"

	"github.com/siderolabs/talos/cmd/talosctl/pkg/talos/bundlecrypt"
)

func newSSHKey(t *testing.T) (string, age.Identity) {
	t.Helper()

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)

	sshPub, err := ssh.NewPublicKey(pub)
	require.NoError(t, err)

	identity, err := agessh.NewEd25519Identity(priv)
	require.NoError(t, err)

	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sshPub))) + " ops@example.com", identity
}

func encryptAndDecrypt(t *testing.T, recipients []bundlecrypt.Recipient, identity age.Identity) string {
	t.Helper()

	var encrypted bytes.Buffer

	w, err := bundlecrypt.Encrypt(&encrypted, recipients)
	require.NoError(t, err)

	_, err = io.WriteString(w, "bundle contents")
	require.NoError(t, err)
	require.NoError(t, w.Close())

	r, err := age.Decrypt(&encrypted, identity)
	require.NoError(t, err)

	plain, err := io.ReadAll(r)
	require.NoError(t, err)

	return string(plain)
}

func TestEncryptsToAnAgeKeyGivenOnTheCommandLine(t *testing.T) {
	t.Parallel()

	identity, err := age.GenerateX25519Identity()
	require.NoError(t, err)

	recipients, err := bundlecrypt.ParseRecipients([]string{identity.Recipient().String()})
	require.NoError(t, err)
	require.Len(t, recipients, 1)
	assert.Equal(t, "age", recipients[0].Kind)
	assert.Equal(t, "command line", recipients[0].Source)

	assert.Equal(t, "bundle contents", encryptAndDecrypt(t, recipients, identity))
}

func TestEncryptsToEveryKeyInARecipientsFile(t *testing.T) {
	t.Parallel()

	ageIdentity, err := age.GenerateX25519Identity()
	require.NoError(t, err)

	sshKey, sshIdentity := newSSHKey(t)

	path := filepath.Join(t.TempDir(), "recipients.txt")
	require.NoError(t, os.WriteFile(path, []byte(strings.Join([]string{
		"# the on-call team",
		"",
		ageIdentity.Recipient().String(),
		sshKey,
	}, "\n")), 0o600))

	recipients, err := bundlecrypt.ParseRecipients([]string{path})
	require.NoError(t, err)
	require.Len(t, recipients, 2)
	assert.Equal(t, path+":3", recipients[0].Source)
	assert.Equal(t, "ssh-ed25519", recipients[1].Kind)
	assert.Equal(t, path+":4", recipients[1].Source)

	assert.Equal(t, "bundle contents", encryptAndDecrypt(t, recipients, ageIdentity))
	assert.Equal(t, "bundle contents", encryptAndDecrypt(t, recipients, sshIdentity))
}

func TestParseRecipientsRejectsWhatItCannotUse(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()

	empty := filepath.Join(dir, "empty.txt")
	require.NoError(t, os.WriteFile(empty, []byte("# nobody yet\n"), 0o600))

	bad := filepath.Join(dir, "bad.txt")
	require.NoError(t, os.WriteFile(bad, []byte("age1notakey\n"), 0o600))

	for _, tc := range []struct {
		name  string
		value string
		want  string
	}{
		{
			name:  "refuses a value that is neither a key nor a file",
			value: "ABCD1234EF",
			want:  `--encrypt-to "ABCD1234EF" is neither a public key (age1... or ssh-...) nor an existing file`,
		},
		{
			name:  "refuses a malformed age key",
			value: "age1notakey",
			want:  "parsing age public key from command line",
		},
		{
			name:  "refuses a file without keys",
			value: empty,
			want:  "recipients file " + empty + " has no public keys",
		},
		{
			name:  "names the file and line of a malformed key",
			value: bad,
			want:  "parsing age public key from " + bad + ":1",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			_, err := bundlecrypt.ParseRecipients([]string{tc.value})
			assert.ErrorContains(t, err, tc.want)
		})
	}
}

func TestEncryptRefusesAnEmptyRecipientList(t *testing.T) {
	t.Parallel()

	_, err := bundlecrypt.Encrypt(io.Discard, nil)
	assert.EqualError(t, err, "encrypting the support bundle: no recipients")
}
