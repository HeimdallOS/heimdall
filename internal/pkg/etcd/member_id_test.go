// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package etcd_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"go.etcd.io/etcd/api/v3/etcdserverpb"
	"go.etcd.io/etcd/server/v3/storage/wal"
	"go.etcd.io/raft/v3/raftpb"
	"go.uber.org/zap/zaptest"
	"google.golang.org/protobuf/proto"

	"github.com/siderolabs/talos/internal/pkg/etcd"
)

const walMemberID = uint64(0xa1a2a3a4a5a6a7a8)

// writeWAL creates a log of the member, with more than one file if a segment is small enough.
func writeWAL(t *testing.T, dataDir string) string {
	t.Helper()

	metadata, err := proto.Marshal(&etcdserverpb.Metadata{NodeID: new(walMemberID), ClusterID: new(uint64(1))})
	require.NoError(t, err)

	require.NoError(t, os.Mkdir(filepath.Join(dataDir, "member"), 0o700))

	dir := filepath.Join(dataDir, "member", "wal")

	log, err := wal.Create(zaptest.NewLogger(t), dir, metadata)
	require.NoError(t, err)

	for index := range uint64(3) {
		require.NoError(t, log.Save(
			&raftpb.HardState{Term: new(uint64(1)), Commit: new(index)},
			[]*raftpb.Entry{{Term: new(uint64(1)), Index: new(index + 1), Data: make([]byte, 512)}},
		))
	}

	require.NoError(t, log.Close())

	return dir
}

func TestMemberID(t *testing.T) {
	segmentSize := wal.SegmentSizeBytes
	wal.SegmentSizeBytes = 256

	t.Cleanup(func() { wal.SegmentSizeBytes = segmentSize })

	dataDir := t.TempDir()
	dir := writeWAL(t, dataDir)

	files, err := filepath.Glob(filepath.Join(dir, "*.wal"))
	require.NoError(t, err)
	require.Greater(t, len(files), 1)

	id, ok, err := etcd.NewDataDir(dataDir).MemberID()
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, walMemberID, id)

	// etcd purges the oldest files, so the checksum of the first one left does not start from zero
	require.NoError(t, os.Remove(files[0]))

	id, ok, err = etcd.NewDataDir(dataDir).MemberID()
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, walMemberID, id)
}

func TestMemberIDUnknown(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name  string
		files map[string]string
	}{
		{name: "no etcd data"},
		{name: "interrupted before the log is written", files: map[string]string{"member/wal.tmp/0.wal.tmp": ""}},
		{name: "empty log", files: map[string]string{"member/wal/0.wal": ""}},
		{name: "damaged log", files: map[string]string{"member/wal/0.wal": "this is not a write-ahead log"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			dataDir := t.TempDir()

			for name, contents := range test.files {
				path := filepath.Join(dataDir, name)
				require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
				require.NoError(t, os.WriteFile(path, []byte(contents), 0o600))
			}

			_, ok, err := etcd.NewDataDir(dataDir).MemberID()
			require.NoError(t, err)
			require.False(t, ok)
		})
	}
}
