// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package nodeapi

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap/zaptest"

	machineapi "github.com/siderolabs/talos/pkg/machinery/api/machine"
	"github.com/siderolabs/talos/pkg/machinery/config/machine"
)

func (m *fakeMachine) Upgrade(_ context.Context, req *machineapi.UpgradeRequest) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.upgrades = append(m.upgrades, req)
	return "upgrade-actor", nil
}

func TestUpgradeValidationAndAuthorization(t *testing.T) {
	t.Parallel()
	const body = `{"apiVersion":"node.heimdallos.dev/v1alpha1","kind":"Upgrade","metadata":{},"spec":{"nodeName":"worker-1","image":"ghcr.io/heimdallos/installer:v1.15.0-heimdall.1"}}`
	const path = "/apis/" + GroupVersion + "/upgrades"
	cases := []struct {
		name, role, body string
		status           int
	}{
		{"reader cannot install code", "os:reader", body, http.StatusForbidden},
		{"operator cannot install code", "os:operator", body, http.StatusForbidden},
		{"target must match this node", "os:admin", strings.ReplaceAll(body, "worker-1", "worker-2"), http.StatusUnprocessableEntity},
		{"invalid image is rejected", "os:admin", strings.ReplaceAll(body, "ghcr.io/heimdallos/installer:v1.15.0-heimdall.1", "https://bad/image"), http.StatusUnprocessableEntity},
		{"unknown fields are rejected", "os:admin", strings.ReplaceAll(body, `"image"`, `"iamge"`), http.StatusBadRequest},
		{"unknown reboot mode is rejected", "os:admin", strings.ReplaceAll(body, `"nodeName"`, `"rebootMode":"force","nodeName"`), http.StatusUnprocessableEntity},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			node := newNode(t, "worker-1", machine.TypeWorker)
			s := NewServer(node, zaptest.NewLogger(t))
			response := serve(t, s, nodeRequest(http.MethodPost, path, tc.role, tc.body))
			assert.Equal(t, tc.status, response.Code, response.Body.String())
			assert.Empty(t, node.upgrades)
		})
	}
	node := newNode(t, "worker-1", machine.TypeWorker)
	s := NewServer(node, zaptest.NewLogger(t))
	response := serve(t, s, nodeRequest(http.MethodPost, path+"?dryRun=All", "os:admin", body))
	require.Equal(t, http.StatusCreated, response.Code, response.Body.String())
	assert.Empty(t, node.upgrades)
	assert.Contains(t, response.Body.String(), "DryRun")
	response = serve(t, s, nodeRequest(http.MethodPost, path, "os:admin", body))
	require.Equal(t, http.StatusCreated, response.Code, response.Body.String())
	require.Len(t, node.upgrades, 1)
	assert.True(t, node.upgrades[0].GetPreserve())
	assert.Contains(t, response.Body.String(), "upgrade-actor")
}

func TestUpgradePassesInstallationOptions(t *testing.T) {
	t.Parallel()
	node := newNode(t, "worker-1", machine.TypeWorker)
	s := NewServer(node, zaptest.NewLogger(t))
	body := `{"apiVersion":"node.heimdallos.dev/v1alpha1","kind":"Upgrade","metadata":{},"spec":{"nodeName":"worker-1","image":"ghcr.io/heimdallos/installer:v1.15.0-heimdall.1","preserve":false,"stage":true,"force":true,"rebootMode":"powercycle"}}`
	response := serve(t, s, nodeRequest(http.MethodPost, "/apis/"+GroupVersion+"/upgrades", "os:admin", body))
	require.Equal(t, http.StatusCreated, response.Code, response.Body.String())
	require.Len(t, node.upgrades, 1)
	req := node.upgrades[0]
	assert.False(t, req.GetPreserve())
	assert.True(t, req.GetStage())
	assert.True(t, req.GetForce())
	assert.Equal(t, machineapi.UpgradeRequest_POWERCYCLE, req.GetRebootMode())
}
