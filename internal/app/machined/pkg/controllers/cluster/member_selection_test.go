// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package cluster

import (
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/siderolabs/talos/pkg/machinery/resources/cluster"
)

func TestMemberSelection(t *testing.T) {
	old := cluster.NewAffiliate(cluster.NamespaceName, "z")
	replacement := cluster.NewAffiliate(cluster.NamespaceName, "a")
	old.TypedSpec().Nodename = "demo-0"
	replacement.TypedSpec().Nodename = "demo-0"
	check := func(want *cluster.Affiliate) {
		t.Helper()
		for _, order := range [][]*cluster.Affiliate{{old, replacement}, {replacement, old}} {
			require.Same(t, want, memberAffiliates(slices.Values(order))["demo-0"])
		}
	}
	old.Metadata().SetCreated(time.Unix(1, 0))
	replacement.Metadata().SetCreated(time.Unix(2, 0))
	old.Metadata().SetUpdated(time.Unix(3, 0))
	check(replacement)
	old.Metadata().SetCreated(time.Unix(2, 0))
	check(replacement)
	old.Metadata().SetCreated(time.Unix(4, 0))
	check(old)
	require.NoError(t, replacement.Metadata().SetOwner((&LocalAffiliateController{}).Name()))
	check(replacement)
}
