// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package nodeapi

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap/zaptest"
	"k8s.io/client-go/kubernetes"

	storageapi "github.com/siderolabs/talos/pkg/machinery/api/storage"
	"github.com/siderolabs/talos/pkg/machinery/config/machine"
)

const wipePath = "/apis/" + GroupVersion + "/wipes"

func (m *fakeMachine) WipeBlockDevices(_ context.Context, req *storageapi.BlockDeviceWipeRequest) error {
	time.Sleep(m.wipeDelay)

	m.mu.Lock()
	defer m.mu.Unlock()

	m.wipes = append(m.wipes, req)

	return m.wipeErr
}

func (m *fakeMachine) wipeRequests() []*storageapi.BlockDeviceWipeRequest {
	m.mu.Lock()
	defer m.mu.Unlock()

	return append([]*storageapi.BlockDeviceWipeRequest(nil), m.wipes...)
}

func wipeBody(spec string) string {
	return `{"apiVersion":"node.heimdallos.dev/v1alpha1","kind":"Wipe","metadata":{},"spec":{` + spec + `}}`
}

func TestWipeNamesTheDevicesAndTheMethod(t *testing.T) {
	t.Parallel()

	node := newNode(t, "worker-1", machine.TypeWorker)
	s := NewServer(node, zaptest.NewLogger(t))

	w := serve(t, s, nodeRequest(http.MethodPost, wipePath, "os:admin",
		wipeBody(`"nodeName":"worker-1","confirmNodeName":"worker-1","devices":["vdb","vdc"],"method":"zeroes"`)))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	assert.Equal(t, []any{"vdb", "vdc"}, decode(t, w)["status"].(map[string]any)["wiped"])

	requests := node.wipeRequests()
	require.Len(t, requests, 1)
	require.Len(t, requests[0].GetDevices(), 2)

	for i, name := range []string{"vdb", "vdc"} {
		assert.Equal(t, name, requests[0].GetDevices()[i].GetDevice())
		assert.Equal(t, storageapi.BlockDeviceWipeDescriptor_ZEROES, requests[0].GetDevices()[i].GetMethod())
	}
}

func TestWipeRefused(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		spec string
		want string
	}{
		"without a confirmation":        {`"nodeName":"worker-1","devices":["vdb"]`, "spec.confirmNodeName: Required value"},
		"with the name of another node": {`"nodeName":"worker-1","confirmNodeName":"worker-2","devices":["vdb"]`, "spec.confirmNodeName: Invalid value"},
		"for another node":              {`"nodeName":"worker-2","confirmNodeName":"worker-2","devices":["vdb"]`, "spec.nodeName: Invalid value"},
		"without devices":               {`"nodeName":"worker-1","confirmNodeName":"worker-1","devices":[]`, "spec.devices: Required value"},
		"with a path for a device":      {`"nodeName":"worker-1","confirmNodeName":"worker-1","devices":["/dev/vdb"]`, "spec.devices[0]: Invalid value"},
		"with an unknown method":        {`"nodeName":"worker-1","confirmNodeName":"worker-1","devices":["vdb"],"method":"burn"`, "spec.method: Unsupported value"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			node := newNode(t, "worker-1", machine.TypeWorker)
			s := NewServer(node, zaptest.NewLogger(t))

			w := serve(t, s, nodeRequest(http.MethodPost, wipePath, "os:admin", wipeBody(test.spec)))
			require.Equal(t, http.StatusUnprocessableEntity, w.Code, w.Body.String())
			assert.Contains(t, w.Body.String(), test.want)
			assert.Empty(t, node.wipeRequests())
		})
	}
}

func TestWipeDryRunWipesNothing(t *testing.T) {
	t.Parallel()

	node := newNode(t, "worker-1", machine.TypeWorker)
	s := NewServer(node, zaptest.NewLogger(t))

	w := serve(t, s, nodeRequest(http.MethodPost, wipePath+"?dryRun=All", "os:admin",
		wipeBody(`"nodeName":"worker-1","confirmNodeName":"worker-1","devices":["vdb"]`)))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	assert.Equal(t, "DryRun", decode(t, w)["status"].(map[string]any)["phase"])
	assert.Empty(t, node.wipeRequests())
}

func TestWipeReportsTheRefusalOfMachined(t *testing.T) {
	t.Parallel()

	node := newNode(t, "worker-1", machine.TypeWorker)
	node.wipeErr = errors.New("block device is mounted or in use")
	s := NewServer(node, zaptest.NewLogger(t))

	w := serve(t, s, nodeRequest(http.MethodPost, wipePath, "os:admin",
		wipeBody(`"nodeName":"worker-1","confirmNodeName":"worker-1","devices":["vda"]`)))
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "mounted or in use")
}

func TestWipeIsForAdminsOnly(t *testing.T) {
	t.Parallel()

	node := newNode(t, "cp-1", machine.TypeControlPlane)
	node.makeControlPlane(t, "cp-1")
	s := NewServer(node, zaptest.NewLogger(t))
	cluster := fakeCluster("cp-1")
	s.kubeClient = func(context.Context) (kubernetes.Interface, error) { return cluster, nil }

	body := wipeBody(`"nodeName":"cp-1","confirmNodeName":"cp-1","devices":["vdb"]`)

	w := serve(t, s, nodeRequest(http.MethodPost, wipePath, "os:operator", body))
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())

	w = serve(t, s, aggregatedRequest(http.MethodPost, wipePath, "reader", body))
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Empty(t, node.wipeRequests())

	w = serve(t, s, aggregatedRequest(http.MethodPost, wipePath, "admin", body))
	assert.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	assert.Len(t, node.wipeRequests(), 1)
}

func TestWipeSlow(t *testing.T) { //nolint:paralleltest // changes wipeAnswerTimeout
	saved := wipeAnswerTimeout
	wipeAnswerTimeout = 50 * time.Millisecond

	t.Cleanup(func() { wipeAnswerTimeout = saved })

	node := newNode(t, "worker-1", machine.TypeWorker)
	node.wipeDelay = 300 * time.Millisecond
	s := NewServer(node, zaptest.NewLogger(t))

	w := serve(t, s, nodeRequest(http.MethodPost, wipePath, "os:admin",
		wipeBody(`"nodeName":"worker-1","confirmNodeName":"worker-1","devices":["vdb"],"method":"zeroes"`)))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "is still wiping")
	assert.NotContains(t, w.Body.String(), `"wiped"`)

	assert.Eventually(t, func() bool { return len(node.wipeRequests()) == 1 }, 5*time.Second, 20*time.Millisecond)
}
