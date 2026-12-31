// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package client

import (
	"context"
	"slices"

	"google.golang.org/grpc/metadata"
)

// QuorumLossHeader is the metadata key which tells a node to stop even if etcd loses its quorum.
//
// It is not a field of the requests, because those messages come from Talos, and a later version of
// Talos could use the same field number for something else.
const QuorumLossHeader = "x-heimdallos-allow-quorum-loss"

const quorumLossAllowed = "true"

// WithQuorumLossAllowed returns a context for requests which stop a node: a reboot, a shutdown, a
// reset, a rollback or an upgrade. The node then does not check if etcd keeps its quorum.
func WithQuorumLossAllowed(ctx context.Context) context.Context {
	md, _ := metadata.FromOutgoingContext(ctx)

	md = md.Copy()
	md.Set(QuorumLossHeader, quorumLossAllowed)

	return metadata.NewOutgoingContext(ctx, md)
}

// QuorumLossAllowed reports whether the request which came with the context allows the node to stop
// even if etcd loses its quorum.
func QuorumLossAllowed(ctx context.Context) bool {
	return slices.Contains(metadata.ValueFromIncomingContext(ctx, QuorumLossHeader), quorumLossAllowed)
}
