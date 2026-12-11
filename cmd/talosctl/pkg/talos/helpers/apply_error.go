// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

// Package helpers holds code that several talosctl commands share.
package helpers

import (
	"fmt"
	"slices"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// RejectedConfigError reports that a node refused a machine configuration.
//
// The node checks a configuration before it stores or applies any of it, so a
// node that refuses one keeps the configuration it had.
type RejectedConfigError struct {
	// Node is the node that refused the configuration, as given on the command line.
	Node string
	// Reason is the explanation the node returned.
	Reason string

	err error
}

// Error implements error.
func (e *RejectedConfigError) Error() string {
	return fmt.Sprintf("node %s rejected the configuration and kept its current one: %s", e.Node, e.Reason)
}

// Unwrap returns the error the node API returned.
func (e *RejectedConfigError) Unwrap() error {
	return e.err
}

// ApplyConfigError explains an error returned by ApplyConfiguration on a node.
//
// When the node refused the configuration, the result is a [RejectedConfigError]
// that carries the node's own reason without the gRPC status prefix. Any other
// error, such as a lost connection, is wrapped with the node name, because then
// talosctl cannot tell whether the node applied the configuration.
func ApplyConfigError(node string, err error) error {
	st, ok := status.FromError(err)
	if !ok {
		return fmt.Errorf("applying the configuration on node %s: %w", node, err)
	}

	if !slices.Contains(refusalCodes, st.Code()) {
		return fmt.Errorf("applying the configuration on node %s: %w", node, err)
	}

	return &RejectedConfigError{
		Node:   node,
		Reason: strings.TrimSpace(st.Message()),
		err:    err,
	}
}

// refusalCodes are the status codes with which a node refuses a configuration
// before it changes anything.
var refusalCodes = []codes.Code{
	codes.InvalidArgument,
	codes.FailedPrecondition,
	codes.PermissionDenied,
	codes.Unimplemented,
}
