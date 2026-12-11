// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package helpers_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/siderolabs/talos/cmd/talosctl/pkg/talos/helpers"
)

func TestApplyConfigError(t *testing.T) {
	t.Parallel()

	validation := status.Error(codes.InvalidArgument, "1 error occurred:\n\t* kubelet config is already set in v1alpha1 config (.machine.kubelet)\n\n")

	for _, tc := range []struct {
		name     string
		err      error
		want     string
		rejected bool
	}{
		{
			name:     "reports a validation failure as a rejection with the node's reason",
			err:      validation,
			want:     "node 10.5.0.5 rejected the configuration and kept its current one: 1 error occurred:\n\t* kubelet config is already set in v1alpha1 config (.machine.kubelet)",
			rejected: true,
		},
		{
			name:     "reports a refused apply mode as a rejection",
			err:      status.Error(codes.FailedPrecondition, "another apply configuration is already in progress"),
			want:     "node 10.5.0.5 rejected the configuration and kept its current one: another apply configuration is already in progress",
			rejected: true,
		},
		{
			name: "does not claim the configuration is unchanged when the connection failed",
			err:  status.Error(codes.Unavailable, "connection refused"),
			want: "applying the configuration on node 10.5.0.5: rpc error: code = Unavailable desc = connection refused",
		},
		{
			name: "wraps an error that is not a gRPC status",
			err:  context.DeadlineExceeded,
			want: "applying the configuration on node 10.5.0.5: context deadline exceeded",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			err := helpers.ApplyConfigError("10.5.0.5", tc.err)

			assert.EqualError(t, err, tc.want)
			assert.ErrorIs(t, err, tc.err)

			var rejected *helpers.RejectedConfigError

			assert.Equal(t, tc.rejected, errors.As(err, &rejected))
		})
	}
}
