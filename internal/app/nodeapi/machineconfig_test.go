// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package nodeapi

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap/zaptest"

	machineapi "github.com/siderolabs/talos/pkg/machinery/api/machine"
	"github.com/siderolabs/talos/pkg/machinery/config/machine"
)

func (m *fakeMachine) ApplyConfiguration(_ context.Context, req *machineapi.ApplyConfigurationRequest) (*machineapi.ApplyConfiguration, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.configs = append(m.configs, req)
	return &machineapi.ApplyConfiguration{Mode: machineapi.ApplyConfigurationRequest_NO_REBOOT, ModeDetails: "configuration validated", Warnings: []string{"test warning"}}, nil
}

const configBody = `{"apiVersion":"node.heimdallos.dev/v1alpha1","kind":"MachineConfig","metadata":{},"spec":{"nodeName":"worker-1","config":"private-key-marker"}}`
const configPath = "/apis/" + GroupVersion + "/machineconfigs"

func TestMachineConfigAuthorizationAndValidation(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, role, body string
		status           int
	}{
		{"reader cannot configure nodes", "os:reader", configBody, http.StatusForbidden},
		{"operator cannot configure nodes", "os:operator", configBody, http.StatusForbidden},
		{"wrong target cannot apply", "os:admin", strings.ReplaceAll(configBody, "worker-1", "worker-2"), http.StatusUnprocessableEntity},
		{"empty configuration is refused", "os:admin", strings.ReplaceAll(configBody, "private-key-marker", ""), http.StatusUnprocessableEntity},
		{"misspelled fields are refused", "os:admin", strings.ReplaceAll(configBody, `"config"`, `"confgi"`), http.StatusBadRequest},
		{"unknown mode is refused", "os:admin", strings.ReplaceAll(configBody, `"config"`, `"mode":"anything","config"`), http.StatusUnprocessableEntity},
		{"try timeout needs try mode", "os:admin", strings.ReplaceAll(configBody, `"config"`, `"tryTimeout":"1m","config"`), http.StatusUnprocessableEntity},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			node := newNode(t, "worker-1", machine.TypeWorker)
			s := NewServer(node, zaptest.NewLogger(t))
			response := serve(t, s, nodeRequest(http.MethodPost, configPath, tc.role, tc.body))
			assert.Equal(t, tc.status, response.Code, response.Body.String())
			assert.Empty(t, node.configs)
		})
	}
}

func TestMachineConfigDryRunDelegatesValidationWithoutEchoingSecrets(t *testing.T) {
	t.Parallel()
	node := newNode(t, "worker-1", machine.TypeWorker)
	s := NewServer(node, zaptest.NewLogger(t))
	response := serve(t, s, nodeRequest(http.MethodPost, configPath+"?dryRun=All", "os:admin", configBody))
	require.Equal(t, http.StatusCreated, response.Code, response.Body.String())
	require.Len(t, node.configs, 1)
	assert.True(t, node.configs[0].GetDryRun())
	assert.Equal(t, machineapi.ApplyConfigurationRequest_AUTO, node.configs[0].GetMode())
	assert.Equal(t, "private-key-marker", string(node.configs[0].GetData()))
	assert.NotContains(t, response.Body.String(), "private-key-marker")
	assert.Contains(t, response.Body.String(), "DryRun")
	assert.Contains(t, response.Body.String(), "test warning")
	assert.Contains(t, response.Body.String(), "NO_REBOOT")
}

func TestMachineConfigTryModePassesTimeout(t *testing.T) {
	t.Parallel()
	node := newNode(t, "worker-1", machine.TypeWorker)
	s := NewServer(node, zaptest.NewLogger(t))
	body := strings.ReplaceAll(configBody, `"config"`, `"mode":"try","tryTimeout":"2m","config"`)
	response := serve(t, s, nodeRequest(http.MethodPost, configPath, "os:admin", body))
	require.Equal(t, http.StatusCreated, response.Code, response.Body.String())
	require.Len(t, node.configs, 1)
	assert.False(t, node.configs[0].GetDryRun())
	assert.Equal(t, machineapi.ApplyConfigurationRequest_TRY, node.configs[0].GetMode())
	assert.Equal(t, 2*time.Minute, node.configs[0].GetTryModeTimeout().AsDuration())
	assert.NotContains(t, response.Body.String(), "private-key-marker")
}
