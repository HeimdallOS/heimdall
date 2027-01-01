// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

// Package etcdbackup encrypts etcd snapshots, stores them in S3 and reads them back.
package etcdbackup

import (
	"cmp"
	"context"
	"crypto/md5" //nolint:gosec // see contentMD5
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

const (
	snapshotPrefix = "heimdall"
	slotLayout     = "20060102T150405Z"
	randomLength   = 8
	snapshotSuffix = ".db.age"

	// S3 takes at most 5 GiB in one request and at most 10000 parts per object.
	partSize = 64 << 20
	maxParts = 10000

	responseTimeout = 5 * time.Minute
	abortTimeout    = 5 * time.Second
)

// Options select the bucket and the credentials.
type Options struct {
	Endpoint, Region, Bucket                   string
	AccessKeyID, SecretAccessKey, SessionToken string
}

// Store keeps encrypted snapshots in a bucket.
type Store struct {
	client   *s3.Client
	bucket   string
	partSize int64
}

// NewStore uses only the given credentials and endpoint. The trusted certificates and the proxy are
// those that the process had when it started.
func NewStore(o Options) *Store {
	transport := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: responseTimeout,
		IdleConnTimeout:       30 * time.Second,
	}

	client := s3.New(s3.Options{
		BaseEndpoint: aws.String(o.Endpoint),
		Region:       o.Region,
		UsePathStyle: true,
		Credentials:  credentials.NewStaticCredentialsProvider(o.AccessKeyID, o.SecretAccessKey, o.SessionToken),
		HTTPClient:   &http.Client{Transport: transport, CheckRedirect: refuseRedirect},
		// Many S3-compatible services do not know the checksums that the SDK adds by default.
		RequestChecksumCalculation: aws.RequestChecksumCalculationWhenRequired,
	})

	return &Store{client: client, bucket: o.Bucket, partSize: partSize}
}

func refuseRedirect(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}

// NewSnapshotKey returns a new object key for the snapshot that a cluster takes for the given time slot.
//
// Only snapshots with the same cluster ID and series count towards the retention limit. The key is
// unique, because a node with a wrong clock can have used the time of this slot before.
func NewSnapshotKey(clusterID, series string, slot time.Time) string {
	cluster := base64.RawURLEncoding.EncodeToString([]byte(clusterID))

	return path.Join(snapshotPrefix, cluster, series, TimeID(slot)+snapshotSuffix)
}

// SnapshotClusterID returns the ID of the cluster that made the snapshot with this object key.
func SnapshotClusterID(key string) (string, error) {
	parts := strings.Split(key, "/")
	if len(parts) != 4 || parts[0] != snapshotPrefix || !isSnapshotName(parts[3]) {
		return "", fmt.Errorf("%q is not the object key of a scheduled snapshot", key)
	}

	id, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", fmt.Errorf("reading the cluster ID in the object key %q: %w", key, err)
	}

	return string(id), nil
}

// TimeID returns a unique name that starts with the time, so that names sort by age.
func TimeID(t time.Time) string {
	return t.UTC().Format(slotLayout) + "-" + strings.ToLower(rand.Text()[:randomLength])
}

// PruneError reports that the snapshot is stored, but old snapshots could not be deleted.
type PruneError struct {
	Err error
}

// Error implements the error interface.
func (e *PruneError) Error() string {
	return "the snapshot is saved, but old ones could not be deleted: " + e.Err.Error()
}

// Unwrap returns the reason.
func (e *PruneError) Unwrap() error {
	return e.Err
}

// Object is an encrypted snapshot in the bucket.
type Object struct {
	// Key is the name of the object, see NewSnapshotKey.
	Key string
	// HMAC is the result of the Authenticator for the key and the content.
	HMAC string
}

func (o Object) metadata() map[string]string {
	return map[string]string{hmacMetadata: o.HMAC}
}

// Save uploads an encrypted snapshot, then deletes all but the newest snapshots of its series. The
// error is a PruneError if only the second step has failed. If keep is zero, it never lists or deletes
// objects, so the credentials do not need the right to do that.
func (s *Store) Save(ctx context.Context, object Object, snapshot io.ReaderAt, size int64, keep int) error {
	if keep < 0 {
		return fmt.Errorf("keeping %d snapshots: the number must not be negative", keep)
	}

	if size < 1 {
		return fmt.Errorf("uploading snapshot %q: it is empty", object.Key)
	}

	if object.HMAC == "" {
		return fmt.Errorf("uploading snapshot %q: it has no HMAC, so nobody could restore it", object.Key)
	}

	upload := s.uploadWhole
	if size > s.partSize {
		upload = s.uploadParts
	}

	if err := upload(ctx, object, snapshot, size); err != nil {
		return fmt.Errorf("uploading snapshot %q: %w", object.Key, err)
	}

	if keep == 0 {
		return nil
	}

	if err := s.prune(ctx, object.Key, keep); err != nil {
		return &PruneError{Err: err}
	}

	return nil
}

func (s *Store) uploadWhole(ctx context.Context, object Object, snapshot io.ReaderAt, size int64) error {
	body := io.NewSectionReader(snapshot, 0, size)

	checksum, err := contentMD5(body)
	if err != nil {
		return err
	}

	_, err = s.client.PutObject(ctx, &s3.PutObjectInput{
		Bucket:        &s.bucket,
		Key:           &object.Key,
		Metadata:      object.metadata(),
		Body:          body,
		ContentLength: &size,
		ContentMD5:    checksum,
	})
	if err != nil {
		return fmt.Errorf("sending %d bytes: %w", size, err)
	}

	return nil
}

func (s *Store) uploadParts(ctx context.Context, object Object, snapshot io.ReaderAt, size int64) (err error) {
	upload, err := s.client.CreateMultipartUpload(ctx, &s3.CreateMultipartUploadInput{
		Bucket: &s.bucket, Key: &object.Key, Metadata: object.metadata(),
	})
	if err != nil {
		return fmt.Errorf("starting an upload in parts: %w", err)
	}

	defer func() {
		if err != nil {
			err = errors.Join(err, s.abort(ctx, object.Key, upload.UploadId))
		}
	}()

	partSize := max(s.partSize, (size+maxParts-1)/maxParts)

	var parts []types.CompletedPart

	for offset := int64(0); offset < size; offset += partSize {
		number := int32(len(parts) + 1)
		body := io.NewSectionReader(snapshot, offset, min(partSize, size-offset))

		checksum, err := contentMD5(body)
		if err != nil {
			return err
		}

		part, err := s.client.UploadPart(ctx, &s3.UploadPartInput{
			Bucket:     &s.bucket,
			Key:        &object.Key,
			UploadId:   upload.UploadId,
			PartNumber: &number,
			Body:       body,
			ContentMD5: checksum,
		})
		if err != nil {
			return fmt.Errorf("sending part %d: %w", number, err)
		}

		parts = append(parts, types.CompletedPart{ETag: part.ETag, PartNumber: &number})
	}

	_, err = s.client.CompleteMultipartUpload(ctx, &s3.CompleteMultipartUploadInput{
		Bucket:          &s.bucket,
		Key:             &object.Key,
		UploadId:        upload.UploadId,
		MultipartUpload: &types.CompletedMultipartUpload{Parts: parts},
	})
	if err != nil {
		return fmt.Errorf("completing the upload of %d parts: %w", len(parts), err)
	}

	return nil
}

// contentMD5 returns the value of the Content-MD5 header. S3 refuses uploads without a checksum if the
// bucket has object lock with a default retention. All S3 services know this header, which is not true
// for the newer checksums.
func contentMD5(body io.ReadSeeker) (*string, error) {
	sum := md5.New() //nolint:gosec // it only finds transmission errors, see Authenticator for the rest

	if _, err := io.Copy(sum, body); err != nil {
		return nil, fmt.Errorf("computing the checksum: %w", err)
	}

	if _, err := body.Seek(0, io.SeekStart); err != nil {
		return nil, fmt.Errorf("going back to the start of the snapshot: %w", err)
	}

	return aws.String(base64.StdEncoding.EncodeToString(sum.Sum(nil))), nil
}

// abort removes the parts of a failed upload, which take up space in the bucket but are not listed.
func (s *Store) abort(ctx context.Context, key string, uploadID *string) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), abortTimeout)
	defer cancel()

	_, err := s.client.AbortMultipartUpload(ctx, &s3.AbortMultipartUploadInput{Bucket: &s.bucket, Key: &key, UploadId: uploadID})
	if err != nil {
		return fmt.Errorf("removing the parts of the failed upload: %w", err)
	}

	return nil
}

// prune deletes the oldest snapshots next to the uploaded one. The age is the time at which the
// storage service got the object, because the clocks of the nodes can differ.
func (s *Store) prune(ctx context.Context, uploaded string, keep int) error {
	snapshots, err := s.list(ctx, path.Dir(uploaded)+"/")
	if err != nil {
		return err
	}

	others := slices.DeleteFunc(snapshots, func(object types.Object) bool {
		return aws.ToString(object.Key) == uploaded
	})

	slices.SortFunc(others, func(a, b types.Object) int {
		return cmp.Or(aws.ToTime(b.LastModified).Compare(aws.ToTime(a.LastModified)), cmp.Compare(aws.ToString(b.Key), aws.ToString(a.Key)))
	})

	for _, old := range others[min(len(others), keep-1):] {
		if _, err = s.client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: &s.bucket, Key: old.Key}); err != nil {
			return fmt.Errorf("deleting old snapshot %q: %w", aws.ToString(old.Key), err)
		}
	}

	return nil
}

// list returns the snapshots directly under the prefix and leaves out every other object.
func (s *Store) list(ctx context.Context, prefix string) ([]types.Object, error) {
	var snapshots []types.Object

	pages := s3.NewListObjectsV2Paginator(s.client, &s3.ListObjectsV2Input{Bucket: &s.bucket, Prefix: &prefix})

	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("listing snapshots under %q in bucket %q: %w", prefix, s.bucket, err)
		}

		for _, object := range page.Contents {
			if isSnapshotName(strings.TrimPrefix(aws.ToString(object.Key), prefix)) {
				snapshots = append(snapshots, object)
			}
		}
	}

	return snapshots, nil
}

func isSnapshotName(name string) bool {
	id, ok := strings.CutSuffix(name, snapshotSuffix)
	slot, random, _ := strings.Cut(id, "-")
	_, err := time.Parse(slotLayout, slot)

	return ok && err == nil && len(random) == randomLength
}
