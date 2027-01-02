// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package etcdbackup

import (
	"crypto/md5" //nolint:gosec // the header Content-MD5 needs it
	"encoding/base64"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"path"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testBucket = "backups"
	testHMAC   = "0123"
	hmacHeader = "X-Amz-Meta-Heimdall-Hmac-Sha256"
)

type fakeObject struct {
	data     string
	hmac     string
	modified time.Time
}

// fakeS3 implements the requests that Store sends. Its clock moves one minute with every new object.
type fakeS3 struct {
	t       *testing.T
	now     time.Time
	objects map[string]fakeObject
	parts   map[string]string
	// partsHMAC is the HMAC of the upload in parts. S3 takes the metadata when such an upload starts.
	partsHMAC string
	// refuse makes the service answer 403 to matching requests.
	refuse func(*http.Request) bool
	token  string
}

func newFakeS3(t *testing.T, existing ...string) (*fakeS3, *Store) {
	t.Helper()

	fake := &fakeS3{t: t, now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), objects: map[string]fakeObject{}, parts: map[string]string{}}

	for _, key := range existing {
		fake.store(key, "")
	}

	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)

	return fake, NewStore(Options{
		Endpoint: server.URL, Region: "us-east-1", Bucket: testBucket,
		AccessKeyID: "id", SecretAccessKey: "secret", SessionToken: "token",
	})
}

func (f *fakeS3) store(key, data string) {
	f.now = f.now.Add(time.Minute)
	f.objects[key] = fakeObject{data: data, modified: f.now}
}

func (f *fakeS3) keys() []string {
	return slices.Sorted(maps.Keys(f.objects))
}

func (f *fakeS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.token = r.Header.Get("X-Amz-Security-Token")

	if f.refuse != nil && f.refuse(r) {
		w.WriteHeader(http.StatusForbidden)

		return
	}

	key := strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, "/"+testBucket), "/")
	query := r.URL.Query()

	switch {
	case r.Method == http.MethodGet && key == "":
		f.list(w, query.Get("prefix"))
	case r.Method == http.MethodGet:
		if hmac := f.objects[key].hmac; hmac != "" {
			w.Header().Set(hmacHeader, hmac)
		}

		io.WriteString(w, f.objects[key].data) //nolint:errcheck
	case r.Method == http.MethodPost && query.Has("uploads"):
		f.partsHMAC = r.Header.Get(hmacHeader)

		fmt.Fprint(w, "<InitiateMultipartUploadResult><UploadId>upload</UploadId></InitiateMultipartUploadResult>")
	case r.Method == http.MethodPut && query.Has("partNumber"):
		w.Header().Set("ETag", query.Get("partNumber"))
		f.parts[query.Get("partNumber")] = f.checkedBody(r)
	case r.Method == http.MethodPut, r.Method == http.MethodPost:
		f.create(w, r, key)
	case r.Method == http.MethodDelete && query.Has("uploadId"):
		clear(f.parts)
	case r.Method == http.MethodDelete:
		delete(f.objects, key)
	default:
		f.t.Errorf("unexpected request %s %s", r.Method, r.URL)
	}
}

// create stores the object of a simple upload, or puts the parts of an upload together.
func (f *fakeS3) create(w http.ResponseWriter, r *http.Request, key string) {
	var data, hmac string

	if r.Method == http.MethodPut {
		data, hmac = f.checkedBody(r), r.Header.Get(hmacHeader)
	} else {
		hmac = f.partsHMAC

		for _, number := range slices.Sorted(maps.Keys(f.parts)) {
			data += f.parts[number]
		}

		clear(f.parts)
		fmt.Fprint(w, "<CompleteMultipartUploadResult/>")
	}

	f.store(key, data)

	object := f.objects[key]
	object.hmac = hmac
	f.objects[key] = object
}

// checkedBody is as strict as S3 is for a bucket with object lock.
func (f *fakeS3) checkedBody(r *http.Request) string {
	data, err := io.ReadAll(r.Body)
	if err != nil {
		f.t.Error(err)
	}

	sum := md5.Sum(data) //nolint:gosec // the header needs it
	assert.Equal(f.t, base64.StdEncoding.EncodeToString(sum[:]), r.Header.Get("Content-MD5"))

	return string(data)
}

func (f *fakeS3) list(w http.ResponseWriter, prefix string) {
	fmt.Fprint(w, "<ListBucketResult>")

	for _, key := range f.keys() {
		if strings.HasPrefix(key, prefix) {
			fmt.Fprintf(w, "<Contents><Key>%s</Key><LastModified>%s</LastModified></Contents>", key, f.objects[key].modified.Format(time.RFC3339))
		}
	}

	fmt.Fprint(w, "</ListBucketResult>")
}

func save(t *testing.T, store *Store, key, data string, keep int) error {
	t.Helper()

	return store.Save(t.Context(), Object{Key: key, HMAC: testHMAC}, strings.NewReader(data), int64(len(data)), keep)
}

// testKey has a fixed random part.
func testKey(cluster, series string, hour int) string {
	return fmt.Sprintf("heimdall/%s/%s/20260103T%02d0000Z-abcdefgh.db.age", base64.RawURLEncoding.EncodeToString([]byte(cluster)), series, hour)
}

func TestNewSnapshotKey(t *testing.T) {
	key := NewSnapshotKey("c/~", "20260101T000000Z-abc", time.Date(2026, 1, 3, 5, 0, 0, 0, time.FixedZone("", 3600)))

	require.Regexp(t, `^heimdall/Yy9-/20260101T000000Z-abc/20260103T040000Z-[a-z2-7]{8}\.db\.age$`, key)
	require.True(t, isSnapshotName(path.Base(key)))
	require.NotEqual(t, NewSnapshotKey("a", "b", time.Unix(0, 0)), NewSnapshotKey("a", "b", time.Unix(0, 0)),
		"a node with a wrong clock can have used the slot before")
}

func TestSnapshotClusterID(t *testing.T) {
	id, err := SnapshotClusterID(NewSnapshotKey("c/~", "20260101T000000Z-abc", time.Unix(0, 0)))
	require.NoError(t, err)
	require.Equal(t, "c/~", id)

	for _, key := range []string{"", "etcd.db", "other/Yy9-/a/20260103T040000Z-abcdefgh.db.age", "heimdall/%/a/20260103T040000Z-abcdefgh.db.age", "heimdall/Yy9-/a/etcd.db"} {
		_, err = SnapshotClusterID(key)
		require.Error(t, err, key)
	}
}

func TestSaveKeepsTheNewestSnapshotsOfTheSeries(t *testing.T) {
	fromFastClock := testKey("cluster", "a", 23)
	old := []string{testKey("cluster", "a", 1), fromFastClock, testKey("cluster", "a", 2)}
	untouched := []string{
		testKey("cluster", "lost", 0), // the cluster that this one has replaced
		testKey("other", "a", 0),
		"heimdall/Y2x1c3Rlcg/a/notes.txt",
		"heimdall/Y2x1c3Rlcg/a/20260103T000000Z.db.age",
		"heimdall/Y2x1c3Rlcg/a/deeper/20260103T000000Z.db.age",
	}

	fake, store := newFakeS3(t, append(old, untouched...)...)
	latest := testKey("cluster", "a", 3)

	require.NoError(t, save(t, store, latest, "data", 2))
	require.ElementsMatch(t, append(untouched, old[2], latest), fake.keys(), "the upload time counts, not the time in the name")
	require.Equal(t, "data", fake.objects[latest].data)
	require.Equal(t, "token", fake.token)

	require.NoError(t, save(t, store, testKey("cluster", "a", 4), "data", 1))
	require.ElementsMatch(t, append(untouched, testKey("cluster", "a", 4)), fake.keys())
}

func TestSaveWithoutRetentionOnlyWrites(t *testing.T) {
	old := testKey("cluster", "a", 1)
	key := testKey("cluster", "a", 2)

	for _, data := range []string{"0123", "0123456789"} {
		fake, store := newFakeS3(t, old)
		store.partSize = 4
		fake.refuse = func(r *http.Request) bool {
			assert.NotContains(t, []string{http.MethodGet, http.MethodDelete}, r.Method, "the credentials may only write")

			return false
		}

		require.NoError(t, save(t, store, key, data, 0))
		require.Equal(t, []string{old, key}, fake.keys())
		require.Equal(t, testHMAC, fake.objects[key].hmac)
	}
}

func TestSaveRefusesToStart(t *testing.T) {
	fake, store := newFakeS3(t)

	require.ErrorContains(t, save(t, store, testKey("cluster", "a", 1), "data", -1), "must not be negative")
	require.ErrorContains(t, store.Save(t.Context(), Object{Key: testKey("cluster", "a", 1)}, strings.NewReader("data"), 4, 1), "no HMAC")
	require.Empty(t, fake.keys())
}

func TestSaveWithoutTheRightToCleanUp(t *testing.T) {
	old := testKey("cluster", "a", 1)
	key := testKey("cluster", "a", 2)

	for _, tc := range []struct {
		name   string
		refuse func(*http.Request) bool
	}{
		{"to list", func(r *http.Request) bool { return r.Method == http.MethodGet }},
		{"to delete", func(r *http.Request) bool { return r.Method == http.MethodDelete }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake, store := newFakeS3(t, old)
			fake.refuse = tc.refuse

			var pruneErr *PruneError

			require.ErrorAs(t, save(t, store, key, "data", 1), &pruneErr)
			require.Equal(t, []string{old, key}, fake.keys())
		})
	}
}

func TestSaveInParts(t *testing.T) {
	fake, store := newFakeS3(t)
	store.partSize = 4
	key := testKey("cluster", "a", 1)

	require.NoError(t, save(t, store, key, "0123456789", 1))
	require.Equal(t, "0123456789", fake.objects[key].data)
}

func TestFailedUploadDeletesNothing(t *testing.T) {
	old := []string{testKey("cluster", "a", 1), testKey("cluster", "a", 2)}

	for _, tc := range []struct {
		name   string
		data   string
		refuse func(*http.Request) bool
	}{
		{"in one request", "0123", func(r *http.Request) bool { return r.Method == http.MethodPut }},
		{"at the second part", "0123456789", func(r *http.Request) bool { return r.URL.Query().Get("partNumber") == "2" }},
		{"at the end of the parts", "0123456789", func(r *http.Request) bool { return r.Method == http.MethodPost && r.URL.Query().Has("uploadId") }},
		{"because the snapshot is empty", "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake, store := newFakeS3(t, old...)
			store.partSize = 4
			fake.refuse = tc.refuse

			require.ErrorContains(t, save(t, store, testKey("cluster", "a", 3), tc.data, 1), "uploading snapshot")
			require.Equal(t, old, fake.keys())
			require.Empty(t, fake.parts)
		})
	}
}
