// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package etcd

import (
	"fmt"
	"os"
	"path/filepath"

	"go.etcd.io/etcd/api/v3/etcdserverpb"
	"go.etcd.io/etcd/client/pkg/v3/fileutil"
	"go.etcd.io/etcd/server/v3/storage/wal"
	"go.etcd.io/etcd/server/v3/storage/wal/walpb"
	"google.golang.org/protobuf/proto"
)

// MemberID returns the member ID which the etcd data belongs to.
//
// etcd itself reports the ID only while it is running, but it refuses to run once the member
// is removed from the cluster. If the ID can't be read from the write-ahead log of etcd,
// the second return value is false.
func (d *DataDir) MemberID() (uint64, bool, error) {
	// the names start with the sequence number, so Glob returns the newest file last
	files, err := filepath.Glob(filepath.Join(d.path, memberDirectory, "wal", "*.wal"))
	if err != nil {
		return 0, false, fmt.Errorf("error listing the etcd write-ahead log: %w", err)
	}

	if len(files) == 0 {
		return 0, false, nil
	}

	f, err := os.Open(files[len(files)-1])
	if err != nil {
		return 0, false, fmt.Errorf("error opening the etcd write-ahead log: %w", err)
	}

	defer f.Close() //nolint:errcheck

	id, ok := walMemberID(wal.NewDecoder(fileutil.NewFileReader(f)))

	return id, ok, nil
}

// walMemberID reads the metadata, which etcd writes to the start of each file after the checksum.
func walMemberID(decoder wal.Decoder) (uint64, bool) {
	var record walpb.Record

	if decoder.Decode(&record) != nil || record.GetType() != wal.CrcType {
		return 0, false
	}

	decoder.UpdateCRC(record.GetCrc())

	if decoder.Decode(&record) != nil || record.GetType() != wal.MetadataType {
		return 0, false
	}

	var metadata etcdserverpb.Metadata

	if proto.Unmarshal(record.Data, &metadata) != nil || metadata.GetNodeID() == 0 {
		return 0, false
	}

	return metadata.GetNodeID(), true
}
