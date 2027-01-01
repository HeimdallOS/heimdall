// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package etcdbackup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"filippo.io/age"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/dustin/go-humanize"

	configetcd "github.com/siderolabs/talos/pkg/machinery/config/types/etcd"
)

const (
	restoreTimeout = 2 * time.Hour

	// maxSnapshotSize keeps a wrong object from filling the disk of the workstation. etcd warns about
	// databases of more than 8 GiB.
	maxSnapshotSize = 16 << 30
)

// The environment variables that hold the credentials for the bucket.
const (
	AccessKeyIDEnv     = "AWS_ACCESS_KEY_ID"
	SecretAccessKeyEnv = "AWS_SECRET_ACCESS_KEY"
	sessionTokenEnv    = "AWS_SESSION_TOKEN"
)

// RestoreOptions say where a snapshot is and which keys belong to it.
type RestoreOptions struct {
	// Source is the snapshot as s3://bucket/key.
	Source           string
	Endpoint, Region string
	// IdentityFile has the age private key.
	IdentityFile string
	// HMACKeyFile has the HMAC key of the cluster that made the snapshot.
	HMACKeyFile string
}

// Restore downloads a snapshot, decrypts it and passes the path of the decrypted file to use. By then the
// file is complete, and its HMAC has shown that a control plane node made it. The files are in a temporary
// directory that only the current user can read, and they are removed when use returns.
func Restore(ctx context.Context, options RestoreOptions, use func(string) error) error {
	store, key, err := openSource(options)
	if err != nil {
		return err
	}

	identities, err := readIdentities(options.IdentityFile)
	if err != nil {
		return err
	}

	hmacKey, err := readHMACKey(options.HMACKeyFile)
	if err != nil {
		return err
	}

	return store.restore(ctx, key, hmacKey, identities, use)
}

func (s *Store) restore(ctx context.Context, key, hmacKey string, identities []age.Identity, use func(string) error) (err error) {
	dir, err := os.MkdirTemp("", "etcd-restore-")
	if err != nil {
		return fmt.Errorf("creating a directory for the snapshot: %w", err)
	}

	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()

	downloadCtx, cancel := context.WithTimeout(ctx, restoreTimeout)
	defer cancel()

	encrypted, err := s.download(downloadCtx, key, hmacKey, dir, maxSnapshotSize)
	if err != nil {
		return fmt.Errorf("downloading snapshot %q from bucket %q: %w", key, s.bucket, err)
	}

	decrypted, err := decrypt(encrypted, identities)
	if err != nil {
		return err
	}

	return use(decrypted)
}

func openSource(options RestoreOptions) (store *Store, key string, err error) {
	bucket, key, err := SnapshotLocation(options.Source)
	if err != nil {
		return nil, "", err
	}

	if !configetcd.ValidBackupEndpoint(options.Endpoint) {
		return nil, "", errors.New("specify an HTTPS origin for the recovery endpoint")
	}

	access := Options{
		Endpoint:        options.Endpoint,
		Region:          options.Region,
		Bucket:          bucket,
		AccessKeyID:     os.Getenv(AccessKeyIDEnv),
		SecretAccessKey: os.Getenv(SecretAccessKeyEnv),
		SessionToken:    os.Getenv(sessionTokenEnv), // only temporary credentials have one
	}

	if access.AccessKeyID == "" || access.SecretAccessKey == "" || access.Region == "" {
		return nil, "", fmt.Errorf("set %s, %s and the recovery region", AccessKeyIDEnv, SecretAccessKeyEnv)
	}

	return NewStore(access), key, nil
}

// download writes the object to a file in dir and returns its path. It fails unless the HMAC is valid.
func (s *Store) download(ctx context.Context, key, hmacKey, dir string, maxSize int64) (path string, err error) {
	object, err := s.client.GetObject(ctx, &s3.GetObjectInput{Bucket: &s.bucket, Key: &key})
	if err != nil {
		return "", fmt.Errorf("opening the object: %w", err)
	}

	defer object.Body.Close() //nolint:errcheck

	file, err := os.Create(filepath.Join(dir, "etcd.db.age"))
	if err != nil {
		return "", fmt.Errorf("creating a file for the encrypted snapshot: %w", err)
	}

	defer func() { err = errors.Join(err, file.Close()) }()

	authenticator := NewAuthenticator(hmacKey, key)

	size, err := io.Copy(io.MultiWriter(file, authenticator), io.LimitReader(object.Body, maxSize+1))
	if err != nil {
		return "", fmt.Errorf("writing the encrypted snapshot to %q: %w", file.Name(), err)
	}

	if size > maxSize {
		return "", fmt.Errorf("the object is larger than %s, which no etcd snapshot should be", humanize.IBytes(uint64(maxSize)))
	}

	if err = authenticator.verify(metadataValue(object.Metadata, hmacMetadata)); err != nil {
		return "", fmt.Errorf("the snapshot cannot be trusted, %w", err)
	}

	return file.Name(), nil
}

// metadataValue ignores the case of the name, because some S3 services do not keep it.
func metadataValue(metadata map[string]string, name string) string {
	for key, value := range metadata {
		if strings.EqualFold(key, name) {
			return value
		}
	}

	return ""
}

func readIdentities(path string) (identities []age.Identity, err error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("opening the age identity file: %w", err)
	}

	defer func() { err = errors.Join(err, file.Close()) }()

	identities, err = age.ParseIdentities(file)
	if err != nil {
		// the reason can quote the private key
		return nil, fmt.Errorf("%q is not an age identity file, specify the output of age-keygen", path)
	}

	return identities, nil
}

// decrypt writes the decrypted snapshot next to the encrypted one and returns its path.
func decrypt(encrypted string, identities []age.Identity) (path string, err error) {
	src, err := os.Open(encrypted)
	if err != nil {
		return "", fmt.Errorf("opening the downloaded snapshot: %w", err)
	}

	defer src.Close() //nolint:errcheck

	reader, err := age.Decrypt(src, identities...)
	if err != nil {
		return "", fmt.Errorf("opening encrypted snapshot: %w", err)
	}

	dst, err := os.OpenFile(strings.TrimSuffix(encrypted, ".age"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", fmt.Errorf("creating a file for the decrypted snapshot: %w", err)
	}

	_, copyErr := io.Copy(dst, reader)
	if err := errors.Join(copyErr, dst.Close()); err != nil {
		return "", fmt.Errorf("decrypting snapshot: %w", err)
	}

	return dst.Name(), nil
}

// SnapshotLocation splits s3://bucket/key.
func SnapshotLocation(source string) (bucket, key string, err error) {
	location, err := url.Parse(source)
	if err != nil || location.Scheme != "s3" || location.Host == "" || location.User != nil ||
		len(location.Path) < 2 || strings.Contains(location.Path, "\n") || location.RawQuery != "" || location.Fragment != "" {
		return "", "", fmt.Errorf("specify a snapshot as s3://bucket/key, %q is not one", source)
	}

	return location.Host, strings.TrimPrefix(location.Path, "/"), nil
}
