// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package nodeapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap/zaptest"
	"google.golang.org/grpc"
	"k8s.io/client-go/kubernetes"

	machineapi "github.com/siderolabs/talos/pkg/machinery/api/machine"
	"github.com/siderolabs/talos/pkg/machinery/config/machine"
)

const (
	removalPath    = "/apis/" + GroupVersion + "/etcdremovals"
	defragmentPath = "/apis/" + GroupVersion + "/etcddefragments"
	downgradePath  = "/apis/" + GroupVersion + "/etcddowngrades"
)

// goneMember is the ID of the member cp-3 in the tests. It is too large for a float64.
const goneMember = 10276657743932975437

// fakeEtcdCalls records the etcd actions a fakeMachine is asked for.
type fakeEtcdCalls struct {
	mu    sync.Mutex
	calls []string

	err   error
	delay time.Duration
}

func (f *fakeEtcdCalls) record(call ...string) error {
	time.Sleep(f.delay)

	f.mu.Lock()
	defer f.mu.Unlock()

	f.calls = append(f.calls, strings.TrimSpace(strings.Join(call, " ")))

	return f.err
}

func (f *fakeEtcdCalls) all() []string {
	f.mu.Lock()
	defer f.mu.Unlock()

	return append([]string(nil), f.calls...)
}

func (m *fakeMachine) EtcdRemoveMember(_ context.Context, id uint64) error {
	if id != goneMember {
		return errors.New("wrong member ID")
	}

	return m.etcdCalls.record("remove")
}

func (m *fakeMachine) EtcdDefragment(context.Context) error { return m.etcdCalls.record("defragment") }

func (m *fakeMachine) EtcdDowngrade(_ context.Context, action, version string) (string, error) {
	return "3.6.0", m.etcdCalls.record(action, version)
}

func etcdBody(kind, spec string) string {
	return `{"apiVersion":"node.heimdallos.dev/v1alpha1","kind":"` + kind + `","metadata":{},"spec":{` + spec + `}}`
}

// newEtcdNode is the control plane node cp-1 in a cluster where the node of the member cp-3 is gone.
func newEtcdNode(t *testing.T) *fakeMachine {
	t.Helper()

	node := newNode(t, "cp-1", machine.TypeControlPlane)
	node.makeControlPlane(t, "cp-1", "cp-2", "cp-3")
	node.etcdMembers = append(node.etcdMembers,
		&machineapi.EtcdMember{Id: 2, Hostname: "cp-2"}, &machineapi.EtcdMember{Id: goneMember, Hostname: "cp-3"})

	return node
}

func TestEtcdActionsReachMachined(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		path, body string
		calls      []string
		phase      string
		message    string
	}{
		"removal": {
			removalPath, etcdBody("EtcdRemoval", `"nodeName":"cp-1","memberID":"8e9e05c52164694d"`),
			[]string{"remove"},
			PhaseAccepted, "node cp-1 removed the member 8e9e05c52164694d (cp-3)",
		},
		"dry run of a removal": {
			removalPath + "?dryRun=All", etcdBody("EtcdRemoval", `"nodeName":"cp-1","memberID":"8e9e05c52164694d"`),
			nil, PhaseDryRun, "would remove the member 8e9e05c52164694d (cp-3)",
		},
		"defragmentation": {
			defragmentPath, etcdBody("EtcdDefragment", `"nodeName":"cp-1"`),
			[]string{"defragment"},
			PhaseAccepted, "node cp-1 defragmented",
		},
		"dry run of a defragmentation": {
			defragmentPath + "?dryRun=All", etcdBody("EtcdDefragment", `"nodeName":"cp-1"`),
			nil, PhaseDryRun, "would defragment",
		},
		"downgrade": {
			downgradePath, etcdBody("EtcdDowngrade", `"nodeName":"cp-1","action":"enable","version":"3.5.0"`),
			[]string{"enable 3.5.0"},
			PhaseAccepted, "to 3.5.0 is enabled",
		},
		"dry run of a downgrade": {
			downgradePath + "?dryRun=All", etcdBody("EtcdDowngrade", `"nodeName":"cp-1","action":"enable","version":"3.5.0"`),
			[]string{"validate 3.5.0"},
			PhaseDryRun, "nothing was changed",
		},
		"canceled downgrade": {
			downgradePath, etcdBody("EtcdDowngrade", `"nodeName":"cp-1","action":"cancel"`),
			[]string{"cancel"},
			PhaseAccepted, "is canceled",
		},
		"dry run of a canceled downgrade": {
			downgradePath + "?dryRun=All", etcdBody("EtcdDowngrade", `"nodeName":"cp-1","action":"cancel"`),
			nil, PhaseDryRun, "would be canceled",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			node := newEtcdNode(t)
			s := NewServer(node, zaptest.NewLogger(t))

			w := serve(t, s, nodeRequest(http.MethodPost, test.path, "os:admin", test.body))
			require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

			status, ok := decode(t, w)["status"].(map[string]any)
			require.True(t, ok)
			assert.Equal(t, test.phase, status["phase"])
			assert.Contains(t, status["message"], test.message)
			assert.Equal(t, test.calls, node.etcdCalls.all())
		})
	}
}

func TestEtcdActionsRefused(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct{ path, body, want string }{
		"removal without an ID":             {removalPath, etcdBody("EtcdRemoval", `"nodeName":"cp-1"`), "spec.memberID: Required value"},
		"removal with an ID not in hex":     {removalPath, etcdBody("EtcdRemoval", `"nodeName":"cp-1","memberID":"cp-3"`), "must be a member ID in hex"},
		"removal of an unknown member":      {removalPath, etcdBody("EtcdRemoval", `"nodeName":"cp-1","memberID":"ff"`), "etcd has no such member"},
		"removal through another node":      {removalPath, etcdBody("EtcdRemoval", `"nodeName":"cp-2","memberID":"8e9e05c52164694d"`), "spec.nodeName: Invalid value"},
		"defragmentation of another node":   {defragmentPath, etcdBody("EtcdDefragment", `"nodeName":"cp-2"`), "spec.nodeName: Invalid value"},
		"downgrade without an action":       {downgradePath, etcdBody("EtcdDowngrade", `"nodeName":"cp-1","version":"3.5.0"`), "spec.action: Required value"},
		"downgrade with an unknown action":  {downgradePath, etcdBody("EtcdDowngrade", `"nodeName":"cp-1","action":"start"`), "spec.action: Unsupported value"},
		"downgrade without a version":       {downgradePath, etcdBody("EtcdDowngrade", `"nodeName":"cp-1","action":"enable"`), "spec.version: Required value"},
		"canceled downgrade with a version": {downgradePath, etcdBody("EtcdDowngrade", `"nodeName":"cp-1","action":"cancel","version":"3.5.0"`), "spec.version: Forbidden"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			node := newEtcdNode(t)
			s := NewServer(node, zaptest.NewLogger(t))

			w := serve(t, s, nodeRequest(http.MethodPost, test.path, "os:admin", test.body))
			require.Equal(t, http.StatusUnprocessableEntity, w.Code, w.Body.String())
			assert.Contains(t, w.Body.String(), test.want)
			assert.Empty(t, node.etcdCalls.all())
		})
	}
}

func TestEtcdRemovalRefusesTheOnlyMember(t *testing.T) {
	t.Parallel()

	node := newNode(t, "cp-1", machine.TypeControlPlane)
	node.makeControlPlane(t, "cp-1")
	s := NewServer(node, zaptest.NewLogger(t))

	w := serve(t, s, nodeRequest(http.MethodPost, removalPath, "os:admin", etcdBody("EtcdRemoval", `"nodeName":"cp-1","memberID":"1"`)))
	require.Equal(t, http.StatusUnprocessableEntity, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "this is the only etcd member")
}

// silentEtcd is a node whose etcd doesn't answer.
type silentEtcd struct{ *fakeMachine }

func (silentEtcd) EtcdMembers(context.Context) ([]*machineapi.EtcdMember, error) {
	return nil, errors.New("etcd doesn't answer")
}

func TestEtcdRemovalRefusedWhenTheMembersAreUnknown(t *testing.T) {
	t.Parallel()

	node := newEtcdNode(t)
	s := NewServer(silentEtcd{node}, zaptest.NewLogger(t))

	w := serve(t, s, nodeRequest(http.MethodPost, removalPath, "os:admin", etcdBody("EtcdRemoval", `"nodeName":"cp-1","memberID":"8e9e05c52164694d"`)))
	require.Equal(t, http.StatusServiceUnavailable, w.Code, w.Body.String())
	assert.Empty(t, node.etcdCalls.all())
}

func TestEtcdActionsReportTheRefusalOfEtcd(t *testing.T) {
	t.Parallel()

	for path, body := range map[string]string{
		removalPath:    etcdBody("EtcdRemoval", `"nodeName":"cp-1","memberID":"8e9e05c52164694d"`),
		defragmentPath: etcdBody("EtcdDefragment", `"nodeName":"cp-1"`),
		downgradePath:  etcdBody("EtcdDowngrade", `"nodeName":"cp-1","action":"cancel"`),
	} {
		node := newEtcdNode(t)
		node.etcdCalls.err = errors.New("unhealthy cluster")
		s := NewServer(node, zaptest.NewLogger(t))

		w := serve(t, s, nodeRequest(http.MethodPost, path, "os:admin", body))
		require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
		assert.Contains(t, w.Body.String(), "unhealthy cluster")
	}
}

func TestEtcdClusterActionsByRole(t *testing.T) {
	t.Parallel()

	for path, test := range map[string]struct {
		body     string
		operator int
	}{
		removalPath:    {etcdBody("EtcdRemoval", `"nodeName":"cp-1","memberID":"8e9e05c52164694d"`), http.StatusForbidden},
		defragmentPath: {etcdBody("EtcdDefragment", `"nodeName":"cp-1"`), http.StatusCreated},
		downgradePath:  {etcdBody("EtcdDowngrade", `"nodeName":"cp-1","action":"cancel"`), http.StatusForbidden},
	} {
		s := NewServer(newEtcdNode(t), zaptest.NewLogger(t))
		cluster := fakeCluster("cp-1")
		s.kubeClient = func(context.Context) (kubernetes.Interface, error) { return cluster, nil }

		for role, want := range map[string]int{"os:reader": http.StatusForbidden, "os:operator": test.operator, "os:admin": http.StatusCreated} {
			w := serve(t, s, nodeRequest(http.MethodPost, path, role, test.body))
			assert.Equal(t, want, w.Code, "%s as %s: %s", path, role, w.Body.String())
		}

		for user, want := range map[string]int{"reader": http.StatusForbidden, "admin": http.StatusCreated} {
			w := serve(t, s, aggregatedRequest(http.MethodPost, path, user, test.body))
			assert.Equal(t, want, w.Code, "%s as %s through kube-apiserver: %s", path, user, w.Body.String())
		}
	}
}

func TestEtcdActionsInClusterRoles(t *testing.T) {
	t.Parallel()

	got := map[string][]string{}

	for _, o := range registrationObjects([]byte("ca")) {
		if o.GetKind() != "ClusterRole" {
			continue
		}

		rules, err := json.Marshal(o.Object["rules"])
		require.NoError(t, err)

		for _, resource := range []string{resourceEtcdRemovals, resourceEtcdDefragments, resourceEtcdDowngrades} {
			if strings.Contains(string(rules), `"`+resource+`"`) {
				got[o.GetName()] = append(got[o.GetName()], resource)
			}
		}
	}

	assert.Equal(t, map[string][]string{
		ClusterRoleOperator: {resourceEtcdDefragments},
		ClusterRoleAdmin:    {resourceEtcdRemovals, resourceEtcdDefragments, resourceEtcdDowngrades},
	}, got)
}

func TestEtcdDefragmentSlow(t *testing.T) { //nolint:paralleltest // changes defragmentAnswerTimeout
	saved := defragmentAnswerTimeout
	defragmentAnswerTimeout = 50 * time.Millisecond

	t.Cleanup(func() { defragmentAnswerTimeout = saved })

	node := newEtcdNode(t)
	node.etcdCalls.delay = 300 * time.Millisecond
	s := NewServer(node, zaptest.NewLogger(t))

	w := serve(t, s, nodeRequest(http.MethodPost, defragmentPath, "os:admin", etcdBody("EtcdDefragment", `"nodeName":"cp-1"`)))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "is still defragmenting")
	assert.Empty(t, node.etcdCalls.all())

	assert.Eventually(t, func() bool { return len(node.etcdCalls.all()) == 1 }, 5*time.Second, 20*time.Millisecond)
}

// fakeDowngradeService answers the validation of a downgrade.
type fakeDowngradeService struct {
	machineapi.MachineServiceClient
}

func (fakeDowngradeService) EtcdDowngradeValidate(context.Context, *machineapi.EtcdDowngradeValidateRequest, ...grpc.CallOption) (*machineapi.EtcdDowngradeValidateResponse, error) {
	return &machineapi.EtcdDowngradeValidateResponse{Messages: []*machineapi.EtcdDowngradeValidate{
		{ClusterDowngrade: &machineapi.EtcdClusterDowngrade{ClusterVersion: "3.6.0"}},
	}}, nil
}

func TestMachinedSocketReturnsThePlainEtcdVersion(t *testing.T) {
	t.Parallel()

	m := &machinedSocket{machine: fakeDowngradeService{}}

	version, err := m.EtcdDowngrade(t.Context(), downgradeValidate, "3.5.0")
	require.NoError(t, err)
	assert.Equal(t, "3.6.0", version)
}
