// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package helpers

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/cosi-project/runtime/pkg/safe"
	"github.com/siderolabs/crypto/x509"

	"github.com/siderolabs/talos/pkg/cluster"
	"github.com/siderolabs/talos/pkg/machinery/client"
	"github.com/siderolabs/talos/pkg/machinery/config"
	configres "github.com/siderolabs/talos/pkg/machinery/resources/config"
)

// OtherCAs are the CAs which the nodes accept besides the ones a rotation works with.
//
// A rotation which was interrupted leaves such a CA, and the next rotation does not know about it.
type OtherCAs struct {
	// API is the name of the API which the CAs are for, such as "Kubernetes API".
	API string
	// ConfigField tells the user where the machine configuration has the accepted CAs.
	ConfigField string

	found []otherCA
}

type otherCA struct {
	crt   []byte
	nodes []string
}

// Record remembers the accepted CAs of a node except for the known ones, and returns them.
//
// It can be called again for the same node, for example if a patch of its machine configuration is retried.
func (o *OtherCAs) Record(nodeIP string, accepted []*x509.PEMEncodedCertificate, known ...[]byte) [][]byte {
	var others [][]byte

	for _, ca := range accepted {
		if slices.ContainsFunc(known, func(crt []byte) bool { return bytes.Equal(crt, ca.Crt) }) {
			continue
		}

		others = append(others, ca.Crt)

		i := slices.IndexFunc(o.found, func(other otherCA) bool { return bytes.Equal(other.crt, ca.Crt) })
		if i == -1 {
			o.found = append(o.found, otherCA{crt: ca.Crt})
			i = len(o.found) - 1
		}

		if !slices.Contains(o.found[i].nodes, nodeIP) {
			o.found[i].nodes = append(o.found[i].nodes, nodeIP)
		}
	}

	return others
}

// Fetch records the accepted CAs of all nodes without changing anything, so it is for the dry-run mode.
func (o *OtherCAs) Fetch(
	ctx context.Context, c *client.Client, nodes []cluster.NodeInfo, accepted func(config.Provider) []*x509.PEMEncodedCertificate, known ...[]byte,
) error {
	for _, node := range nodes {
		nodeIP := node.InternalIP.String()

		cfg, err := safe.StateGetByID[*configres.MachineConfig](client.WithNode(ctx, nodeIP), c.State(), configres.ActiveID)
		if err != nil {
			return fmt.Errorf("error fetching machine config of node %s: %w", nodeIP, err)
		}

		o.Record(nodeIP, accepted(cfg.Provider()), known...)
	}

	return nil
}

// Print lists the CAs, or prints nothing if there are none.
func (o *OtherCAs) Print(printf func(format string, args ...any), removed, dryRun bool) {
	if len(o.found) == 0 {
		return
	}

	switch {
	case removed && dryRun:
		printf("> Other %s CAs to be removed from the accepted CAs (dry-run):\n", o.API)
	case removed:
		printf("> Other %s CAs removed from the accepted CAs:\n", o.API)
	default:
		printf("> The nodes still accept other %[1]s CAs, a client certificate issued by one of them gives access to the %[1]s:\n", o.API)
	}

	for _, other := range o.found {
		summary, err := CASummary(other.crt)
		if err != nil {
			// the rotation is done by now, so this is no reason to fail
			summary = []string{err.Error()}
		}

		printf("  - %s\n", strings.Join(append(summary, "nodes:       "+strings.Join(other.nodes, ", ")), "\n    "))
	}

	if !removed {
		printf("> An interrupted rotation leaves such a CA. If nobody needs it, add `--remove-other-cas` to the next rotation, "+
			"or remove it from %s of these nodes.\n", o.ConfigField)
	}
}
