// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package cluster

import (
	"iter"

	"github.com/siderolabs/talos/pkg/machinery/resources/cluster"
)

// A replacement gets a new identity while discovery can retain its predecessor
// for another TTL. Select once before writing so readers never see both in turn.
func memberAffiliates(all iter.Seq[*cluster.Affiliate]) map[string]*cluster.Affiliate {
	members := make(map[string]*cluster.Affiliate)
	for candidate := range all {
		name := candidate.TypedSpec().Nodename
		if name == "" {
			continue
		}
		if current := members[name]; current == nil || preferAffiliate(candidate, current) {
			members[name] = candidate
		}
	}
	return members
}

func preferAffiliate(candidate, current *cluster.Affiliate) bool {
	a, b := candidate.Metadata(), current.Metadata()
	local := (&LocalAffiliateController{}).Name()
	if (a.Owner() == local) != (b.Owner() == local) {
		return a.Owner() == local
	}
	// Discovery has no incarnation timestamp. On a surviving peer the
	// replacement is first observed later. Endpoint refreshes of an old
	// identity must never make that identity newer.
	if !a.Created().Equal(b.Created()) {
		return a.Created().After(b.Created())
	}
	return a.ID() < b.ID()
}
