// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package cluster

import (
	"crypto/rand"
	"encoding/hex"
	"io"

	"github.com/jxskiss/base62"

	"github.com/siderolabs/talos/pkg/machinery/constants"
	"github.com/siderolabs/talos/pkg/machinery/resources/cluster"
)

// IdentitySpec adapter provides identity generation.
//
//nolint:revive
func IdentitySpec(r *cluster.IdentitySpec) identity {
	return identity{
		IdentitySpec: r,
	}
}

type identity struct {
	*cluster.IdentitySpec
}

// Generate new identity.
func (a identity) Generate() error {
	buf := make([]byte, constants.DefaultNodeIdentitySize)

	if _, err := io.ReadFull(rand.Reader, buf); err != nil {
		return err
	}

	a.IdentitySpec.NodeID = base62.EncodeToString(buf)
	a.IdentitySpec.HostnamePrefix = constants.HostnamePrefix

	return nil
}

// HostnamePrefix returns the prefix of the hostname the node generates for itself.
//
// Identities created before HeimdallOS recorded the prefix keep the prefix
// their node has always used, so an upgrade does not rename the node.
func (a identity) HostnamePrefix() string {
	if a.IdentitySpec.HostnamePrefix == "" {
		return constants.LegacyHostnamePrefix
	}

	return a.IdentitySpec.HostnamePrefix
}

// ConvertMachineID returns /etc/machine-id compatible representation.
func (a identity) ConvertMachineID() ([]byte, error) {
	raw, err := base62.DecodeString(a.IdentitySpec.NodeID)
	if err != nil {
		return nil, err
	}

	buf := make([]byte, 32)
	hex.Encode(buf, raw[:16])

	return buf, nil
}
