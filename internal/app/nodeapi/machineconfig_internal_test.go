// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package nodeapi

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap/zaptest"

	machineapi "github.com/siderolabs/talos/pkg/machinery/api/machine"
	"github.com/siderolabs/talos/pkg/machinery/config/machine"
)

const machineConfigPath = "/apis/" + GroupVersion + "/machineconfigs"

func (m *fakeMachine) ApplyConfiguration(_ context.Context, req *machineapi.ApplyConfigurationRequest) (*machineapi.ApplyConfiguration, error) {
	m.mu.Lock()
	m.applyConfigRequests = append(m.applyConfigRequests, req)
	err := m.applyConfigError
	m.mu.Unlock()

	if err != nil {
		return nil, err
	}

	return &machineapi.ApplyConfiguration{ModeDetails: "applied without reboot"}, nil
}

func mcBody(spec string) string {
	return `{"apiVersion":"node.heimdallos.dev/v1alpha1","kind":"MachineConfig","metadata":{},"spec":{` + spec + `}}`
}

func TestMachineConfigAccepted(t *testing.T) {
	t.Parallel()

	node := newNode(t, "worker-1", machine.TypeWorker)
	s := NewServer(node, zaptest.NewLogger(t))

	w := serve(t, s, nodeRequest(http.MethodPost, machineConfigPath, "os:admin", mcBody(`"nodeName":"worker-1","data":"machine:\n  type: worker\n"`)))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	body := decode(t, w)
	assert.Equal(t, "Accepted", body["status"].(map[string]any)["phase"])
	assert.Contains(t, body["status"].(map[string]any)["modeDetails"], "applied")
}

func TestMachineConfigRefused(t *testing.T) {
	t.Parallel()

	const data = `"nodeName":"worker-1","data":"machine: {}"`

	for name, test := range map[string]struct{ spec, want string }{
		"without data":                       {`"nodeName":"worker-1"`, "spec.data: Required value"},
		"for another node":                   {`"nodeName":"worker-2","data":"machine: {}"`, "spec.nodeName: Invalid value"},
		"with an unknown mode":               {data + `,"mode":"bad-mode"`, "spec.mode: Unsupported value"},
		"with a timeout that isn't a length": {data + `,"mode":"try","tryModeTimeout":"soon"`, "spec.tryModeTimeout: Invalid value"},
		"with a timeout but not in try mode": {data + `,"tryModeTimeout":"2m"`, "spec.tryModeTimeout: Forbidden"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			node := newNode(t, "worker-1", machine.TypeWorker)
			s := NewServer(node, zaptest.NewLogger(t))

			w := serve(t, s, nodeRequest(http.MethodPost, machineConfigPath, "os:admin", mcBody(test.spec)))
			require.Equal(t, http.StatusUnprocessableEntity, w.Code, w.Body.String())
			assert.Contains(t, w.Body.String(), test.want)
			assert.Empty(t, node.applyConfigRequests)
		})
	}
}

// TestMachineConfigDryRunGoesToMachined: machined checks the configuration in both cases, and only
// the field DryRun tells it whether to apply it.
func TestMachineConfigDryRunGoesToMachined(t *testing.T) {
	t.Parallel()

	for query, want := range map[string]struct {
		dryRun bool
		phase  string
	}{
		"":            {false, "Accepted"},
		"?dryRun=All": {true, "DryRun"},
	} {
		t.Run(want.phase, func(t *testing.T) {
			t.Parallel()

			node := newNode(t, "worker-1", machine.TypeWorker)
			s := NewServer(node, zaptest.NewLogger(t))

			w := serve(t, s, nodeRequest(http.MethodPost, machineConfigPath+query, "os:admin", mcBody(`"nodeName":"worker-1","data":"machine: {}"`)))
			require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
			assert.Equal(t, want.phase, decode(t, w)["status"].(map[string]any)["phase"])

			require.Len(t, node.applyConfigRequests, 1)
			assert.Equal(t, want.dryRun, node.applyConfigRequests[0].GetDryRun())
		})
	}
}

func TestMachineConfigThatMachinedRefuses(t *testing.T) {
	t.Parallel()

	for _, query := range []string{"", "?dryRun=All"} {
		node := newNode(t, "worker-1", machine.TypeWorker)
		node.applyConfigError = errors.New("unknown keys found during decoding")
		s := NewServer(node, zaptest.NewLogger(t))

		w := serve(t, s, nodeRequest(http.MethodPost, machineConfigPath+query, "os:admin", mcBody(`"nodeName":"worker-1","data":"secret: 42"`)))
		require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
		assert.Contains(t, w.Body.String(), "unknown keys found")
		assert.NotContains(t, w.Body.String(), "secret: 42", "a configuration contains keys and must not get into errors")
	}
}
