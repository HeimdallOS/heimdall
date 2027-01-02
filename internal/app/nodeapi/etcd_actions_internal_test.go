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

// EtcdAlarmDisarm and EtcdForfeitLeadership on fakeMachine.

func (m *fakeMachine) EtcdAlarmDisarm(context.Context) ([]*machineapi.EtcdMemberAlarm, error) {
	return m.etcdAlarms, nil
}

func (m *fakeMachine) EtcdForfeitLeadership(context.Context) (string, error) {
	return m.etcdNewLeader, nil
}

// etcdActionBody is a request of the given kind for the node cp-1.
func etcdActionBody(kind string) string {
	return `{"apiVersion":"node.heimdallos.dev/v1alpha1","kind":"` + kind + `","metadata":{},"spec":{"nodeName":"cp-1"}}`
}

func TestEtcdAlarmDisarmAccepted(t *testing.T) {
	t.Parallel()

	node := newNode(t, "cp-1", machine.TypeControlPlane)
	node.makeControlPlane(t, "cp-1")
	node.etcdAlarms = []*machineapi.EtcdMemberAlarm{
		{MemberId: 10276657743932975437, Alarm: machineapi.EtcdMemberAlarm_NOSPACE},
	}
	s := NewServer(node, zaptest.NewLogger(t))

	w := serve(t, s, nodeRequest(http.MethodPost, "/apis/"+GroupVersion+"/etcdalarmsdisarm", "os:admin", etcdActionBody("EtcdAlarmDisarm")))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	body := decode(t, w)
	assert.Equal(t, "Accepted", body["status"].(map[string]any)["phase"])
	alarms := body["status"].(map[string]any)["alarms"].([]any)
	assert.Len(t, alarms, 1)
	assert.Equal(t, "NOSPACE", alarms[0].(map[string]any)["alarm"])
	assert.Equal(t, "8e9e05c52164694d", alarms[0].(map[string]any)["memberID"])
}

func TestEtcdAlarmDisarmDryRun(t *testing.T) {
	t.Parallel()

	node := newNode(t, "cp-1", machine.TypeControlPlane)
	node.makeControlPlane(t, "cp-1")
	s := NewServer(node, zaptest.NewLogger(t))

	w := serve(t, s, nodeRequest(http.MethodPost, "/apis/"+GroupVersion+"/etcdalarmsdisarm?dryRun=All", "os:admin", etcdActionBody("EtcdAlarmDisarm")))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	assert.Equal(t, "DryRun", decode(t, w)["status"].(map[string]any)["phase"])
}

func TestEtcdActionsByRole(t *testing.T) {
	t.Parallel()

	const (
		disarms  = "/apis/" + GroupVersion + "/etcdalarmsdisarm"
		forfeits = "/apis/" + GroupVersion + "/etcdforfeits"
	)

	for name, test := range map[string]struct {
		path, role, body string
		want             int
	}{
		"a reader can't disarm alarms":         {disarms, "os:reader", etcdActionBody("EtcdAlarmDisarm"), http.StatusForbidden},
		"an operator disarms alarms":           {disarms, "os:operator", etcdActionBody("EtcdAlarmDisarm"), http.StatusCreated},
		"an operator can't forfeit the leader": {forfeits, "os:operator", etcdActionBody("EtcdForfeitLeadership"), http.StatusForbidden},
		"an admin forfeits the leader":         {forfeits, "os:admin", etcdActionBody("EtcdForfeitLeadership"), http.StatusCreated},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			node := newNode(t, "cp-1", machine.TypeControlPlane)
			node.makeControlPlane(t, "cp-1", "cp-2")
			node.etcdMembers = append(node.etcdMembers, &machineapi.EtcdMember{Id: 2, Hostname: "cp-2"})
			s := NewServer(node, zaptest.NewLogger(t))

			w := serve(t, s, nodeRequest(http.MethodPost, test.path, test.role, test.body))
			assert.Equal(t, test.want, w.Code, w.Body.String())
		})
	}
}

func TestEtcdForfeitLeadershipRefusedWhenTheMembersAreUnknown(t *testing.T) {
	t.Parallel()

	node := newNode(t, "cp-1", machine.TypeControlPlane)
	node.makeControlPlane(t, "cp-1", "cp-2")
	node.etcdMembersErr = errors.New("etcd doesn't answer")
	s := NewServer(node, zaptest.NewLogger(t))

	w := serve(t, s, nodeRequest(http.MethodPost, "/apis/"+GroupVersion+"/etcdforfeits", "os:admin", etcdActionBody("EtcdForfeitLeadership")))
	require.Equal(t, http.StatusServiceUnavailable, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "etcd doesn't answer")
}

func TestEtcdForfeitLeadershipAccepted(t *testing.T) {
	t.Parallel()

	node := newNode(t, "cp-1", machine.TypeControlPlane)
	node.makeControlPlane(t, "cp-1", "cp-2", "cp-3")
	node.etcdMembers = append(node.etcdMembers, &machineapi.EtcdMember{Id: 2, Hostname: "cp-2"})
	node.etcdNewLeader = "cp-2"
	s := NewServer(node, zaptest.NewLogger(t))

	w := serve(t, s, nodeRequest(http.MethodPost, "/apis/"+GroupVersion+"/etcdforfeits", "os:admin", etcdActionBody("EtcdForfeitLeadership")))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	body := decode(t, w)
	assert.Equal(t, "Accepted", body["status"].(map[string]any)["phase"])
	assert.Equal(t, "cp-2", body["status"].(map[string]any)["newLeader"])
}

func TestEtcdForfeitLeadershipRefusesSingleMember(t *testing.T) {
	t.Parallel()

	node := newNode(t, "cp-1", machine.TypeControlPlane)
	node.makeControlPlane(t, "cp-1") // only one member
	s := NewServer(node, zaptest.NewLogger(t))

	w := serve(t, s, nodeRequest(http.MethodPost, "/apis/"+GroupVersion+"/etcdforfeits", "os:admin", etcdActionBody("EtcdForfeitLeadership")))
	require.Equal(t, http.StatusUnprocessableEntity, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "only etcd member")
}

func TestEtcdForfeitLeadershipDryRun(t *testing.T) {
	t.Parallel()

	node := newNode(t, "cp-1", machine.TypeControlPlane)
	node.makeControlPlane(t, "cp-1", "cp-2")
	node.etcdMembers = append(node.etcdMembers, &machineapi.EtcdMember{Id: 2, Hostname: "cp-2"})
	s := NewServer(node, zaptest.NewLogger(t))

	w := serve(t, s, nodeRequest(http.MethodPost, "/apis/"+GroupVersion+"/etcdforfeits?dryRun=All", "os:admin", etcdActionBody("EtcdForfeitLeadership")))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	assert.Equal(t, "DryRun", decode(t, w)["status"].(map[string]any)["phase"])
}
