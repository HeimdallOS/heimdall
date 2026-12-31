// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

// Package role defines the roles that decide what a user or a service may do on a node.
package role

// NodeAPI is the role of the nodeapi service towards machined. It allows the methods that nodeapi
// calls and nothing else.
//
// It is not in [All], so a certificate with this role gives a user no access.
const NodeAPI = Role(Prefix + "nodeapi")
