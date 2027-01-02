// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package etcdbackup

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/siderolabs/talos/internal/pkg/etcdbackup"
	"github.com/siderolabs/talos/pkg/machinery/constants"
)

func snapshotFile(t *testing.T) *os.File {
	t.Helper()

	path := filepath.Join(t.TempDir(), "snapshot")
	require.NoError(t, os.WriteFile(path, []byte("encrypted"), 0o600))

	file, err := os.Open(path)
	require.NoError(t, err)
	t.Cleanup(func() { file.Close() }) //nolint:errcheck

	return file
}

func TestRunUploadsStandardInput(t *testing.T) {
	uploads := map[string]string{}

	var hmac string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut {
			fmt.Fprint(w, "<ListBucketResult/>")

			return
		}

		data, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}

		uploads[r.URL.Path] = string(data)
		hmac = r.Header.Get("X-Amz-Meta-Heimdall-Hmac-Sha256")
	}))
	defer server.Close()

	t.Setenv(etcdbackup.AccessKeyIDEnv, "id")
	t.Setenv(etcdbackup.SecretAccessKeyEnv, "secret")

	args := []string{"--endpoint=" + server.URL, "--region=us-east-1", "--bucket=backups", "--key=heimdall/a/b/20260101T000000Z.db.age", "--hmac=0123", "--keep=1"}
	require.NoError(t, run(t.Context(), args, snapshotFile(t)))
	require.Equal(t, map[string]string{"/backups/heimdall/a/b/20260101T000000Z.db.age": "encrypted"}, uploads)
	require.Equal(t, "0123", hmac)
}

func TestExitCode(t *testing.T) {
	require.Equal(t, constants.EtcdBackupExitNotPruned, exitCode(fmt.Errorf("saving: %w", &etcdbackup.PruneError{Err: errors.New("403")})))
	require.Equal(t, 1, exitCode(errors.New("no route to host")))
}

func TestRunNeedsCredentials(t *testing.T) {
	t.Setenv(etcdbackup.AccessKeyIDEnv, "")
	t.Setenv(etcdbackup.SecretAccessKeyEnv, "")

	require.ErrorContains(t, run(t.Context(), nil, snapshotFile(t)), "no credentials")
}
