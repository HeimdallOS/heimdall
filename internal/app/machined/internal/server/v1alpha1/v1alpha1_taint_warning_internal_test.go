// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package runtime

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siderolabs/talos/pkg/machinery/config/config"
	"github.com/siderolabs/talos/pkg/machinery/config/configloader"
)

func loadConfig(t *testing.T, machineType, taints string) config.Config {
	t.Helper()

	cfg, err := configloader.NewFromBytes([]byte(`version: v1alpha1
machine:
  type: ` + machineType + `
  nodeTaints: {` + taints + `}
cluster:
  controlPlane:
    endpoint: https://10.5.0.2:6443
`))
	require.NoError(t, err)

	return cfg
}

func TestWorkerTaintWarnings(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name    string
		current config.Config
		next    config.Config
		warns   bool
	}{
		{
			name:    "warns when a worker gets a new taint",
			current: loadConfig(t, "worker", ""),
			next:    loadConfig(t, "worker", "dedicated: storage:NoSchedule"),
			warns:   true,
		},
		{
			name:    "warns when a worker loses a taint",
			current: loadConfig(t, "worker", "dedicated: storage:NoSchedule"),
			next:    loadConfig(t, "worker", ""),
			warns:   true,
		},
		{
			name:    "stays quiet when the taints of a worker do not change",
			current: loadConfig(t, "worker", "dedicated: storage:NoSchedule"),
			next:    loadConfig(t, "worker", "dedicated: storage:NoSchedule"),
		},
		{
			name:    "stays quiet for a control plane node, which applies taints with an admin credential",
			current: loadConfig(t, "controlplane", ""),
			next:    loadConfig(t, "controlplane", "dedicated: storage:NoSchedule"),
		},
		{
			name: "stays quiet for the first configuration of a node, which registers with its taints",
			next: loadConfig(t, "worker", "dedicated: storage:NoSchedule"),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			warnings := workerTaintWarnings(tc.current, tc.next)

			if tc.warns {
				assert.Equal(t, []string{workerTaintsWarning}, warnings)
			} else {
				assert.Empty(t, warnings)
			}
		})
	}
}
