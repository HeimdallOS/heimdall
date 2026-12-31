// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package certtime_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/siderolabs/talos/internal/pkg/certtime"
	"github.com/siderolabs/talos/internal/pkg/ntp"
)

// A smaller value leaves a gap: the clock moves back too little for new certificates, but too much for the old ones.
func TestClockSkewCoversStepsWithoutNewCertificates(t *testing.T) {
	require.GreaterOrEqual(t, certtime.ClockSkew, ntp.EpochLimit)
}
