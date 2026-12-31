// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package client

import (
	"context"
	"errors"
	"slices"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

// QuorumLossHeader is the metadata key which tells a node to stop even if etcd loses its quorum.
//
// It is not a field of the requests, because those messages come from Talos, and a later version of
// Talos could use the same field number for something else.
const QuorumLossHeader = "x-heimdallos-allow-quorum-loss"

const quorumLossAllowed = "true"

// quorumLossReason and errorDomain mark the answer of a node which does not stop. The status code is
// not enough, because a node also answers with it when its platform does not support the request.
const (
	quorumLossReason = "ETCD_QUORUM_LOSS"
	errorDomain      = "heimdallos.dev"
	// reasonKey holds the message without the hint.
	reasonKey = "reason"
)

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

// NewQuorumLossError returns the answer of a node which does not stop, because etcd would lose its quorum.
//
// The hint tells the user of talosctl how to go ahead anyway, or is empty. Another client has its own
// way, see QuorumLossReason.
func NewQuorumLossError(reason, hint string) error {
	message := reason
	if hint != "" {
		message += "; " + hint
	}

	answer := status.New(codes.FailedPrecondition, message)

	detailed, err := answer.WithDetails(&errdetails.ErrorInfo{
		Reason:   quorumLossReason,
		Domain:   errorDomain,
		Metadata: map[string]string{reasonKey: reason},
	})
	if err != nil {
		return answer.Err()
	}

	return detailed.Err()
}

// QuorumLossReason returns why the node does not stop, if the error is, or wraps, one from NewQuorumLossError.
func QuorumLossReason(err error) (reason string, ok bool) {
	var answer interface{ GRPCStatus() *status.Status }

	if !errors.As(err, &answer) {
		return "", false
	}

	for _, detail := range answer.GRPCStatus().Details() {
		if info, isInfo := detail.(*errdetails.ErrorInfo); isInfo && info.GetReason() == quorumLossReason && info.GetDomain() == errorDomain {
			return info.GetMetadata()[reasonKey], true
		}
	}

	return "", false
}
