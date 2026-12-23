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

const (
	upgradePath  = "/apis/" + GroupVersion + "/upgrades"
	upgradeImage = "ghcr.io/heimdallos/installer:v1.15.0-heimdall.3"
)

func (m *fakeMachine) Upgrade(ctx context.Context, req *machineapi.UpgradeRequest) (string, error) {
	if m.upgradeDelay > 0 {
		select {
		case <-time.After(m.upgradeDelay):
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	m.upgrades = append(m.upgrades, req)

	return "upgrade-actor", nil
}

func (m *fakeMachine) upgradeRequests() []*machineapi.UpgradeRequest {
	m.mu.Lock()
	defer m.mu.Unlock()

	return append([]*machineapi.UpgradeRequest(nil), m.upgrades...)
}

func upgradeBody(spec string) string {
	return `{"apiVersion":"node.heimdallos.dev/v1alpha1","kind":"Upgrade","metadata":{},"spec":{` + spec + `}}`
}

func TestUpgradeRefusesInvalidRequests(t *testing.T) {
	t.Parallel()

	valid := `"nodeName":"worker-1","image":"` + upgradeImage + `"`

	for _, tc := range []struct {
		name, role, spec string
		status           int
		message          string
	}{
		{"a reader may not install an image", "os:reader", valid, http.StatusForbidden, ""},
		{"an operator may not install an image", "os:operator", valid, http.StatusForbidden, ""},
		{"the node must be the one the request reached", "os:admin", `"nodeName":"worker-2","image":"` + upgradeImage + `"`, http.StatusUnprocessableEntity, "send it to that node or through the cluster API"},
		{"the image is required", "os:admin", `"nodeName":"worker-1"`, http.StatusUnprocessableEntity, "spec.image: Required value"},
		{"a URL is not an image reference", "os:admin", `"nodeName":"worker-1","image":"https://ghcr.io/heimdallos/installer"`, http.StatusUnprocessableEntity, "without a URL scheme"},
		{"a misspelled field is refused", "os:admin", `"nodeName":"worker-1","iamge":"` + upgradeImage + `"`, http.StatusBadRequest, "iamge"},
		{"the removed preserve option is refused", "os:admin", valid + `,"preserve":false`, http.StatusBadRequest, "preserve"},
		{"force is not a reboot mode of an upgrade", "os:admin", valid + `,"rebootMode":"force"`, http.StatusUnprocessableEntity, "spec.rebootMode: Unsupported value"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			node := newNode(t, "worker-1", machine.TypeWorker)
			s := NewServer(node, zaptest.NewLogger(t))

			w := serve(t, s, nodeRequest(http.MethodPost, upgradePath, tc.role, upgradeBody(tc.spec)))
			assert.Equal(t, tc.status, w.Code, w.Body.String())
			assert.Contains(t, w.Body.String(), tc.message)
			assert.Empty(t, node.upgradeRequests())
		})
	}
}

func TestUpgradeWorker(t *testing.T) {
	t.Parallel()

	node := newNode(t, "worker-1", machine.TypeWorker)
	s := NewServer(node, zaptest.NewLogger(t))
	body := upgradeBody(`"nodeName":"worker-1","image":"` + upgradeImage + `"`)

	w := serve(t, s, nodeRequest(http.MethodPost, upgradePath+"?dryRun=All", "os:admin", body))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	assert.Equal(t, PhaseDryRun, decode(t, w)["status"].(map[string]any)["phase"])
	assert.Empty(t, node.upgradeRequests())

	w = serve(t, s, nodeRequest(http.MethodPost, upgradePath, "os:admin", body))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	out := decode(t, w)
	status := out["status"].(map[string]any)
	assert.Equal(t, PhaseAccepted, status["phase"])
	assert.Equal(t, "upgrade-actor", status["actorID"])
	assert.NotEmpty(t, status["fromVersion"])
	assert.Equal(t, "worker-1", out["metadata"].(map[string]any)["labels"].(map[string]any)[NodeLabel])
	assert.True(t, strings.HasPrefix(out["metadata"].(map[string]any)["name"].(string), "worker-1-"))

	requests := node.upgradeRequests()
	require.Len(t, requests, 1)
	assert.Equal(t, upgradeImage, requests[0].GetImage())
	assert.True(t, requests[0].GetPreserve(), "the installer keeps the data on an upgrade")
	assert.False(t, requests[0].GetForce())
	assert.False(t, requests[0].GetStage())
}

func TestUpgradePassesStageAndRebootMode(t *testing.T) {
	t.Parallel()

	node := newNode(t, "worker-1", machine.TypeWorker)
	s := NewServer(node, zaptest.NewLogger(t))
	body := upgradeBody(`"nodeName":"worker-1","image":"` + upgradeImage + `","stage":true,"rebootMode":"powercycle"`)

	w := serve(t, s, nodeRequest(http.MethodPost, upgradePath, "os:admin", body))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "at its next reboot")

	requests := node.upgradeRequests()
	require.Len(t, requests, 1)
	assert.True(t, requests[0].GetStage())
	assert.Equal(t, machineapi.UpgradeRequest_POWERCYCLE, requests[0].GetRebootMode())
}

// TestUpgradeQuorum: while a control plane node reboots into the new version, its etcd member is
// down, so the upgrade is refused when the other members could not keep quorum.
func TestUpgradeQuorum(t *testing.T) {
	t.Parallel()

	threeMembers := []*machineapi.EtcdMember{
		{Id: 1, Hostname: "cp-1", ClientUrls: []string{"https://10.5.0.2:2379"}},
		{Id: 2, Hostname: "cp-2", ClientUrls: []string{"https://10.5.0.3:2379"}},
		{Id: 3, Hostname: "cp-3", ClientUrls: []string{"https://10.5.0.4:2379"}},
	}

	for _, tc := range []struct {
		name            string
		members         []*machineapi.EtcdMember
		down            []string
		allowQuorumLoss bool
		refusal         string
	}{
		{name: "the only member may be upgraded, as with talosctl", members: []*machineapi.EtcdMember{{Id: 1, Hostname: "cp-1"}}},
		{name: "one of three healthy members may be upgraded", members: threeMembers},
		{
			name:    "one of two members is refused",
			members: threeMembers[:2],
			refusal: "etcd would keep 1 of 2 members, but it needs 2 to keep quorum",
		},
		{
			name:    "one of three members is refused when another does not answer",
			members: threeMembers,
			down:    []string{"https://10.5.0.3:2379"},
			refusal: "etcd would keep 1 of 3 members (cp-2 already not answering)",
		},
		{
			name:            "allowQuorumLoss overrides the refusal",
			members:         threeMembers,
			down:            []string{"https://10.5.0.3:2379"},
			allowQuorumLoss: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			node := newNode(t, "cp-1", machine.TypeControlPlane)
			node.makeControlPlane(t, "cp-1", "cp-2", "cp-3")
			node.etcdMembers = tc.members
			node.downURLs = tc.down

			spec := `"nodeName":"cp-1","image":"` + upgradeImage + `"`
			if tc.allowQuorumLoss {
				spec += `,"allowQuorumLoss":true`
			}

			s := NewServer(node, zaptest.NewLogger(t))
			w := serve(t, s, nodeRequest(http.MethodPost, upgradePath, "os:admin", upgradeBody(spec)))

			if tc.refusal != "" {
				require.Equal(t, http.StatusUnprocessableEntity, w.Code, w.Body.String())
				assert.Contains(t, w.Body.String(), tc.refusal)
				assert.Contains(t, w.Body.String(), "set spec.allowQuorumLoss to true")
				assert.Empty(t, node.upgradeRequests())

				return
			}

			require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

			requests := node.upgradeRequests()
			require.Len(t, requests, 1)
			assert.Equal(t, tc.allowQuorumLoss, requests[0].GetForce(), "allowQuorumLoss also skips the etcd check of machined")
		})
	}
}

// TestUpgradeSlowPull: when machined takes longer than a request may to pull the image, the
// request returns and the upgrade goes on.
func TestUpgradeSlowPull(t *testing.T) { //nolint:paralleltest // changes upgradeAnswerTimeout
	saved := upgradeAnswerTimeout
	upgradeAnswerTimeout = 50 * time.Millisecond

	t.Cleanup(func() { upgradeAnswerTimeout = saved })

	node := newNode(t, "worker-1", machine.TypeWorker)
	node.upgradeDelay = 300 * time.Millisecond

	s := NewServer(node, zaptest.NewLogger(t))
	w := serve(t, s, nodeRequest(http.MethodPost, upgradePath, "os:admin", upgradeBody(`"nodeName":"worker-1","image":"`+upgradeImage+`"`)))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "is still pulling")
	assert.Empty(t, node.upgradeRequests())

	assert.Eventually(t, func() bool { return len(node.upgradeRequests()) == 1 }, 5*time.Second, 20*time.Millisecond)
}

// TestUpgradeRefusedWhenEtcdIsUnknown: a node whose type cannot be read may run an etcd member,
// so the upgrade is refused while its etcd member list cannot be read.
func TestUpgradeRefusedWhenEtcdIsUnknown(t *testing.T) {
	t.Parallel()

	node := newNode(t, "node-1", machine.TypeUnknown)
	s := NewServer(node, zaptest.NewLogger(t))

	w := serve(t, s, nodeRequest(http.MethodPost, upgradePath, "os:admin", upgradeBody(`"nodeName":"node-1","image":"`+upgradeImage+`"`)))
	require.Equal(t, http.StatusUnprocessableEntity, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "the etcd member list cannot be read")
	assert.Empty(t, node.upgradeRequests())
}
