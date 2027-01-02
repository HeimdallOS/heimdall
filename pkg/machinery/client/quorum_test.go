// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package client_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/siderolabs/talos/pkg/machinery/client"
)

func TestQuorumLossReason(t *testing.T) {
	t.Parallel()

	refusal := client.NewQuorumLossError("refusing to reboot", `"talosctl reboot --mode force" reboots anyway`)
	assert.Equal(t, codes.FailedPrecondition, status.Code(refusal))
	assert.ErrorContains(t, refusal, `refusing to reboot; "talosctl reboot --mode force" reboots anyway`)

	reason, ok := client.QuorumLossReason(fmt.Errorf("rebooting: %w", refusal))
	assert.True(t, ok)
	assert.Equal(t, "refusing to reboot", reason, "without the flag of talosctl and the text of the wrapping error")

	assert.ErrorContains(t, client.NewQuorumLossError("refusing to roll back", ""), "desc = refusing to roll back")

	for _, other := range []error{
		nil,
		errors.New("refusing to reboot"),
		status.Error(codes.FailedPrecondition, "method is not supported in container mode"),
	} {
		_, ok = client.QuorumLossReason(other)
		assert.False(t, ok, "%v", other)
	}
}
