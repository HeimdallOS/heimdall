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
	"strings"
	"time"

	"filippo.io/age"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	configetcd "github.com/siderolabs/talos/pkg/machinery/config/types/etcd"
)

const restoreTimeout = 2 * time.Hour

// The environment variables that hold the credentials for the bucket.
const (
	AccessKeyIDEnv     = "AWS_ACCESS_KEY_ID"
	SecretAccessKeyEnv = "AWS_SECRET_ACCESS_KEY"
	sessionTokenEnv    = "AWS_SESSION_TOKEN"
)

// Restore downloads the snapshot at s3://bucket/key, decrypts it with the age identity file and passes
// the path of the decrypted file to use. The file is complete and authentic by then, and it is removed
// when use returns.
func Restore(ctx context.Context, source, endpoint, region, identityFile string, use func(string) error) (err error) {
	bucket, key, err := snapshotLocation(source)
	if err != nil {
		return err
	}

	if !configetcd.ValidBackupEndpoint(endpoint) {
		return errors.New("specify an HTTPS origin for the recovery endpoint")
	}

	options := Options{
		Endpoint:        endpoint,
		Region:          region,
		Bucket:          bucket,
		AccessKeyID:     os.Getenv(AccessKeyIDEnv),
		SecretAccessKey: os.Getenv(SecretAccessKeyEnv),
		SessionToken:    os.Getenv(sessionTokenEnv), // only temporary credentials have one
	}

	if options.AccessKeyID == "" || options.SecretAccessKey == "" || region == "" {
		return fmt.Errorf("set %s, %s and the recovery region", AccessKeyIDEnv, SecretAccessKeyEnv)
	}

	identities, err := readIdentities(identityFile)
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(ctx, restoreTimeout)
	defer cancel()

	result, err := NewStore(options).client.GetObject(ctx, &s3.GetObjectInput{Bucket: &bucket, Key: &key})
	if err != nil {
		return fmt.Errorf("downloading snapshot %q: %w", source, err)
	}

	defer func() { err = errors.Join(err, result.Body.Close()) }()

	return decrypt(result.Body, identities, use)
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

func decrypt(src io.Reader, identities []age.Identity, use func(string) error) (err error) {
	reader, err := age.Decrypt(src, identities...)
	if err != nil {
		return fmt.Errorf("opening encrypted snapshot: %w", err)
	}

	file, err := os.CreateTemp("", "etcd-*.db")
	if err != nil {
		return fmt.Errorf("creating a file for the decrypted snapshot: %w", err)
	}

	defer func() { err = errors.Join(err, os.Remove(file.Name())) }()

	_, copyErr := io.Copy(file, reader)
	if err := errors.Join(copyErr, file.Close()); err != nil {
		return fmt.Errorf("decrypting snapshot: %w", err)
	}

	return use(file.Name())
}

func snapshotLocation(source string) (bucket, key string, err error) {
	location, err := url.Parse(source)
	if err != nil || location.Scheme != "s3" || location.Host == "" || location.User != nil || len(location.Path) < 2 || location.RawQuery != "" || location.Fragment != "" {
		return "", "", fmt.Errorf("specify a snapshot as s3://bucket/key, %q is not one", source)
	}

	return location.Host, strings.TrimPrefix(location.Path, "/"), nil
}
