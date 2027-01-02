// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sync/errgroup"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/siderolabs/talos/internal/app/nodeapi"
	"github.com/siderolabs/talos/pkg/machinery/config/machine"
)

// TestMockAnswersEveryCallOfNodeAPI fails when nodeapi asks machined for something new that the mock
// doesn't know yet.
func TestMockAnswersEveryCallOfNodeAPI(t *testing.T) {
	t.Parallel()

	keys, err := newPKI()
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()

	c := &cluster{pki: keys}

	st, err := newState(ctx, controlPlaneName, machine.TypeControlPlane, c)
	require.NoError(t, err)

	// t.TempDir() is too long for a socket on a Mac
	dir, err := os.MkdirTemp("", "mocknode") //nolint:usetesting
	require.NoError(t, err)

	t.Cleanup(func() { assert.NoError(t, os.RemoveAll(dir)) })

	var group errgroup.Group

	socket := filepath.Join(dir, "machined.sock")
	require.NoError(t, newMachined(controlPlaneName, st, c, false).start(ctx, &group, socket))

	node, connection, err := nodeapi.ConnectMachine(ctx, socket)
	require.NoError(t, err)

	for name, method := range reflect.ValueOf(node).Methods() {
		switch name.Name {
		case "Resources", "Diagnostics", "EtcdMemberStatus", "SupportBundle":
			// the first two return a client, the third asks etcd, and the last collects what it gets
			continue
		}

		arguments := []reflect.Value{reflect.ValueOf(ctx)}
		for i := 1; i < method.Type().NumIn(); i++ {
			arguments = append(arguments, reflect.Zero(method.Type().In(i)))
		}

		for _, result := range method.Call(arguments) {
			err, _ := reflect.TypeAssert[error](result)

			// a refusal arrives with the first message of a stream
			if stream, ok := reflect.TypeAssert[io.ReadCloser](result); ok && stream != nil {
				_, err = io.Copy(io.Discard, stream)
				require.NoError(t, stream.Close(), name.Name)
			}

			assert.NotEqual(t, codes.Unimplemented, status.Code(err), "%s: %v", name.Name, err)
		}
	}

	require.NoError(t, connection.Close())
	cancel()
	require.NoError(t, group.Wait())
}
