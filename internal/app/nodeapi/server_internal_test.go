// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package nodeapi

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cosi-project/runtime/pkg/resource/meta"
	"github.com/cosi-project/runtime/pkg/state"
	"github.com/cosi-project/runtime/pkg/state/impl/inmem"
	"github.com/cosi-project/runtime/pkg/state/registry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap/zaptest"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	authorizationv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	commonapi "github.com/siderolabs/talos/pkg/machinery/api/common"
	diagnosticsapi "github.com/siderolabs/talos/pkg/machinery/api/heimdall/diagnostics"
	machineapi "github.com/siderolabs/talos/pkg/machinery/api/machine"
	"github.com/siderolabs/talos/pkg/machinery/client"
	"github.com/siderolabs/talos/pkg/machinery/config/machine"
	"github.com/siderolabs/talos/pkg/machinery/resources/block"
	"github.com/siderolabs/talos/pkg/machinery/resources/cluster"
	"github.com/siderolabs/talos/pkg/machinery/resources/config"
	"github.com/siderolabs/talos/pkg/machinery/resources/etcd"
	"github.com/siderolabs/talos/pkg/machinery/resources/k8s"
	"github.com/siderolabs/talos/pkg/machinery/resources/network"
	runtimeres "github.com/siderolabs/talos/pkg/machinery/resources/runtime"
	"github.com/siderolabs/talos/pkg/machinery/resources/secrets"
)

// fakeMachine is a node with COSI state in memory, which records the actions it is asked for.
type fakeMachine struct {
	st                state.State
	diagnosticsClient diagnosticsapi.DiagnosticsClient

	etcdMembers    []*machineapi.EtcdMember
	etcdMembersErr error
	// downURLs are the etcd client URLs of members that do not answer
	downURLs []string
	// upgradeDelay is how long an upgrade request takes, as machined pulls the image first
	upgradeDelay time.Duration

	mu      sync.Mutex
	reboots []*machineapi.RebootRequest
	// rebootErr is the answer to a reboot which does not allow etcd to lose its quorum
	rebootErr error
	resets    []*machineapi.ResetRequest
	upgrades  []*machineapi.UpgradeRequest
	// quorumLossAllowed is what the last reset or reboot said about the quorum of etcd
	quorumLossAllowed bool
	imageListCalls    []*commonapi.ContainerdInstance
	// pullDelay and pullErr are how long an image pull takes and how it ends
	pullDelay     time.Duration
	pullErr       error
	pulls         []imagePullCall
	etcdAlarms    []*machineapi.EtcdMemberAlarm
	etcdNewLeader string
	captures      []*machineapi.PacketCaptureRequest
	// supportBundle writes the support bundle of the node
	supportBundle func(w io.Writer) error
	// etcdCalls records the etcd actions
	etcdCalls fakeEtcdCalls
}

func (m *fakeMachine) Resources() state.State { return m.st }

func (m *fakeMachine) Services(context.Context) ([]*machineapi.ServiceInfo, error) {
	return []*machineapi.ServiceInfo{
		{Id: "kubelet", State: "Running", Health: &machineapi.ServiceHealth{Healthy: true}},
		{Id: "etcd", State: "Running", Health: &machineapi.ServiceHealth{Unknown: true}},
	}, nil
}

func (m *fakeMachine) ServiceLog(_ context.Context, id string, _ bool, _ int) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader(id + " line 1\n" + id + " line 2\n")), nil
}

func (m *fakeMachine) EtcdMembers(context.Context) ([]*machineapi.EtcdMember, error) {
	return m.etcdMembers, m.etcdMembersErr
}

func (m *fakeMachine) EtcdMemberStatus(_ context.Context, clientURL string) error {
	if slices.Contains(m.downURLs, clientURL) {
		return errors.New("context deadline exceeded")
	}

	return nil
}

func (m *fakeMachine) Reboot(ctx context.Context, req *machineapi.RebootRequest) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	md, _ := metadata.FromOutgoingContext(ctx)
	m.quorumLossAllowed = client.QuorumLossAllowed(metadata.NewIncomingContext(ctx, md))

	if m.rebootErr != nil && !m.quorumLossAllowed {
		// the real client wraps what machined answers
		return "", fmt.Errorf("rebooting: %w", m.rebootErr)
	}

	m.reboots = append(m.reboots, req)

	return "reboot-actor", nil
}

func (m *fakeMachine) Reset(ctx context.Context, req *machineapi.ResetRequest) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.resets = append(m.resets, req)

	md, _ := metadata.FromOutgoingContext(ctx)
	m.quorumLossAllowed = client.QuorumLossAllowed(metadata.NewIncomingContext(ctx, md))

	return "reset-actor", nil
}

func (m *fakeMachine) SupportBundle(_ context.Context, _ string, w io.Writer) error {
	return m.supportBundle(w)
}

// newNode builds a node called name of the machine type, with resource definitions for one
// ordinary and one sensitive COSI type.
func newNode(t *testing.T, name string, machineType machine.Type) *fakeMachine {
	t.Helper()

	ctx := t.Context()
	st := state.WrapCore(inmem.NewState())

	resources := registry.NewResourceRegistry(st)
	require.NoError(t, resources.RegisterDefault(ctx))

	for _, r := range []meta.ResourceWithRD{&network.LinkStatus{}, &secrets.API{}} {
		require.NoError(t, resources.Register(ctx, r))
	}

	nodename := k8s.NewNodename(k8s.NamespaceName, k8s.NodenameID)
	nodename.TypedSpec().Nodename = name
	require.NoError(t, st.Create(ctx, nodename))

	hostname := network.NewHostnameStatus(network.NamespaceName, network.HostnameID)
	hostname.TypedSpec().Hostname = name
	require.NoError(t, st.Create(ctx, hostname))

	mt := config.NewMachineType()
	mt.SetMachineType(machineType)
	require.NoError(t, st.Create(ctx, mt))

	status := runtimeres.NewMachineStatus()
	status.TypedSpec().Stage = runtimeres.MachineStageRunning
	status.TypedSpec().Status.Ready = true
	require.NoError(t, st.Create(ctx, status))

	disk := block.NewSystemDisk(block.NamespaceName, block.SystemDiskID)
	disk.TypedSpec().DevPath = "/dev/vda"
	require.NoError(t, st.Create(ctx, disk))

	link := network.NewLinkStatus(network.NamespaceName, "eth0")
	link.TypedSpec().HardwareAddr = []byte{0x02, 0, 0, 0, 0, 1}
	require.NoError(t, st.Create(ctx, link))

	return &fakeMachine{st: st}
}

// makeControlPlane makes the node an etcd member of a cluster with the given other nodes.
func (m *fakeMachine) makeControlPlane(t *testing.T, name string, clusterMembers ...string) {
	t.Helper()

	ctx := t.Context()

	member := etcd.NewMember(etcd.NamespaceName, etcd.LocalMemberID)
	member.TypedSpec().MemberID = etcd.FormatMemberID(1)
	require.NoError(t, m.st.Create(ctx, member))

	m.etcdMembers = []*machineapi.EtcdMember{{Id: 1, Hostname: name}}

	for _, hostname := range append([]string{name}, clusterMembers...) {
		cm := cluster.NewMember(cluster.NamespaceName, hostname)
		cm.TypedSpec().Hostname = hostname
		require.NoError(t, m.st.Create(ctx, cm))
	}
}

func clientCert(org string) *x509.Certificate {
	return &x509.Certificate{Subject: pkix.Name{CommonName: "client", Organization: []string{org}}}
}

// nodeRequest builds a request from a node API client with a certificate of the role.
func nodeRequest(method, path, role, body string) *http.Request {
	r := httptest.NewRequestWithContext(context.Background(), method, path, strings.NewReader(body))

	cert := clientCert(role)

	r.TLS = &tls.ConnectionState{
		ServerName:       "172.20.0.2",
		PeerCertificates: []*x509.Certificate{cert},
		VerifiedChains:   [][]*x509.Certificate{{cert}},
	}

	return r
}

// aggregatedRequest builds a request kube-apiserver proxies for user.
func aggregatedRequest(method, path, user, body string) *http.Request {
	r := httptest.NewRequestWithContext(context.Background(), method, path, strings.NewReader(body))

	cert := &x509.Certificate{Subject: pkix.Name{CommonName: FrontProxyClientName}}

	r.TLS = &tls.ConnectionState{
		ServerName:       AggregatedServerName,
		PeerCertificates: []*x509.Certificate{cert},
		VerifiedChains:   [][]*x509.Certificate{{cert}},
	}

	r.Header.Set(headerRemoteUser, user)
	r.Header.Add(headerRemoteGroup, "system:authenticated")

	return r
}

func serve(t *testing.T, s *Server, r *http.Request) *httptest.ResponseRecorder {
	t.Helper()

	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)

	return w
}

func decode(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()

	var out map[string]any

	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out), w.Body.String())

	return out
}

func TestDiscovery(t *testing.T) {
	t.Parallel()

	s := NewServer(newNode(t, "worker-1", machine.TypeWorker), zaptest.NewLogger(t))

	w := serve(t, s, nodeRequest(http.MethodGet, "/apis/"+GroupVersion, "os:reader", ""))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var list metav1.APIResourceList

	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &list))

	byName := map[string]metav1.APIResource{}

	for _, r := range list.APIResources {
		byName[r.Name] = r
	}

	assert.Equal(t, []string{"get", "list"}, []string(byName["nodeinfos"].Verbs))
	assert.Equal(t, []string{"create"}, []string(byName["resets"].Verbs))
	assert.Equal(t, []string{"get"}, []string(byName["nodeservices/log"].Verbs))
	assert.Equal(t, []string{"get"}, []string(byName["supportbundles/archive"].Verbs))
	assert.Contains(t, byName["linkstatuses"].ShortNames, "links")
	assert.Equal(t, "LinkStatus", byName["linkstatuses"].Kind)

	// sensitive resources, such as certificates and keys, are never served
	assert.NotContains(t, byName, "apicertificates")

	for name := range byName {
		assert.NotContains(t, name, "certificate")
	}
}

func TestListAndTable(t *testing.T) {
	t.Parallel()

	s := NewServer(newNode(t, "worker-1", machine.TypeWorker), zaptest.NewLogger(t))

	w := serve(t, s, nodeRequest(http.MethodGet, "/apis/"+GroupVersion+"/nodeinfos", "os:reader", ""))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	list := decode(t, w)
	assert.Equal(t, "NodeInfoList", list["kind"])

	items := list["items"].([]any)
	require.Len(t, items, 1)

	info := items[0].(map[string]any)
	status := info["status"].(map[string]any)

	assert.Equal(t, "worker-1", info["metadata"].(map[string]any)["name"])
	assert.Equal(t, "worker", status["machineType"])
	assert.Equal(t, "running", status["stage"])
	assert.Equal(t, true, status["ready"])

	r := nodeRequest(http.MethodGet, "/apis/"+GroupVersion+"/linkstatuses", "os:reader", "")
	r.Header.Set("Accept", "application/json;as=Table;v=v1;g=meta.k8s.io,application/json")

	w = serve(t, s, r)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var table metav1.Table

	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &table))
	require.Len(t, table.Rows, 1)
	assert.Equal(t, "Name", table.ColumnDefinitions[0].Name)
	assert.Equal(t, "worker-1.eth0", table.Rows[0].Cells[0])
	assert.Equal(t, "worker-1", table.Rows[0].Cells[1])
	assert.Equal(t, "eth0", table.Rows[0].Cells[2])

	w = serve(t, s, nodeRequest(http.MethodGet, "/apis/"+GroupVersion+"/nodeservices/worker-1.kubelet", "os:reader", ""))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, "healthy", decode(t, w)["status"].(map[string]any)["health"])

	w = serve(t, s, nodeRequest(http.MethodGet, "/apis/"+GroupVersion+"/nodeservices/worker-2.kubelet", "os:reader", ""))
	assert.Equal(t, http.StatusNotFound, w.Code)

	w = serve(t, s, nodeRequest(http.MethodGet, "/apis/"+GroupVersion+"/nodeinfos?watch=true", "os:reader", ""))
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}

func TestServiceLog(t *testing.T) {
	t.Parallel()

	s := NewServer(newNode(t, "worker-1", machine.TypeWorker), zaptest.NewLogger(t))

	w := serve(t, s, nodeRequest(http.MethodGet, "/apis/"+GroupVersion+"/nodeservices/worker-1.kubelet/log?tailLines=10", "os:reader", ""))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, "kubelet line 1\nkubelet line 2\n", w.Body.String())

	w = serve(t, s, nodeRequest(http.MethodGet, "/apis/"+GroupVersion+"/nodeservices/worker-1.nosuch/log", "os:reader", ""))
	assert.Equal(t, http.StatusNotFound, w.Code)
}

func resetBody(spec string) string {
	return `{"apiVersion":"node.heimdallos.dev/v1alpha1","kind":"Reset","metadata":{"name":"r1"},"spec":{` + spec + `}}`
}

func TestResetConfirmation(t *testing.T) {
	t.Parallel()

	node := newNode(t, "worker-1", machine.TypeWorker)
	s := NewServer(node, zaptest.NewLogger(t))

	path := "/apis/" + GroupVersion + "/resets"

	for _, tc := range []struct {
		name    string
		role    string
		body    string
		code    int
		message string
	}{
		{
			name: "reader may not reset",
			role: "os:reader", body: resetBody(`"nodeName":"worker-1","confirmNodeName":"worker-1"`),
			code: http.StatusForbidden, message: "needs the node API role os:admin",
		},
		{
			name: "operator may not reset",
			role: "os:operator", body: resetBody(`"nodeName":"worker-1","confirmNodeName":"worker-1"`),
			code: http.StatusForbidden, message: "needs the node API role os:admin",
		},
		{
			name: "no confirmation",
			role: "os:admin", body: resetBody(`"nodeName":"worker-1"`),
			code: http.StatusUnprocessableEntity, message: `spec.confirmNodeName: Required value: must be "worker-1"`,
		},
		{
			name: "wrong confirmation",
			role: "os:admin", body: resetBody(`"nodeName":"worker-1","confirmNodeName":"worker-2"`),
			code: http.StatusUnprocessableEntity, message: `spec.confirmNodeName: Invalid value: "worker-2": must be "worker-1"`,
		},
		{
			name: "misspelled field",
			role: "os:admin", body: resetBody(`"nodeName":"worker-1","confirmNodename":"worker-1"`),
			code: http.StatusBadRequest, message: "confirmNodename",
		},
		{
			name: "another node",
			role: "os:admin", body: resetBody(`"nodeName":"worker-2","confirmNodeName":"worker-1"`),
			code: http.StatusUnprocessableEntity, message: `this request reached node "worker-1"`,
		},
	} {
		w := serve(t, s, nodeRequest(http.MethodPost, path, tc.role, tc.body))
		assert.Equal(t, tc.code, w.Code, "%s: %s", tc.name, w.Body.String())
		assert.Contains(t, decode(t, w)["message"], tc.message, tc.name)
	}

	assert.Empty(t, node.resets, "no refused reset may reach the node")

	w := serve(t, s, nodeRequest(http.MethodPost, path+"?dryRun=All", "os:admin", resetBody(`"nodeName":"worker-1","confirmNodeName":"worker-1"`)))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	status := decode(t, w)["status"].(map[string]any)
	assert.Equal(t, PhaseDryRun, status["phase"])
	assert.Contains(t, status["wipes"], "the whole system disk /dev/vda")
	assert.Empty(t, node.resets, "a dry run does not reset")

	w = serve(t, s, nodeRequest(http.MethodPost, path, "os:admin",
		resetBody(`"nodeName":"worker-1","confirmNodeName":"worker-1","graceful":false,"systemLabelsToWipe":["STATE"]`)))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	assert.Equal(t, PhaseAccepted, decode(t, w)["status"].(map[string]any)["phase"])

	require.Len(t, node.resets, 1)
	assert.False(t, node.resets[0].GetGraceful())
	assert.Equal(t, "STATE", node.resets[0].GetSystemPartitionsToWipe()[0].GetLabel())
}

func TestResetQuorum(t *testing.T) {
	t.Parallel()

	node := newNode(t, "cp-1", machine.TypeControlPlane)
	node.makeControlPlane(t, "cp-1", "worker-1")

	s := NewServer(node, zaptest.NewLogger(t))
	path := "/apis/" + GroupVersion + "/resets"

	// the only control plane of a cluster with a worker
	w := serve(t, s, nodeRequest(http.MethodPost, path, "os:admin", resetBody(`"nodeName":"cp-1","confirmNodeName":"cp-1"`)))
	require.Equal(t, http.StatusUnprocessableEntity, w.Code, w.Body.String())
	assert.Contains(t, decode(t, w)["message"], "removes every etcd member (cp-1)")
	assert.Contains(t, decode(t, w)["message"], "set spec.allowQuorumLoss to true")
	assert.Empty(t, node.resets)

	w = serve(t, s, nodeRequest(http.MethodPost, path, "os:admin", resetBody(`"nodeName":"cp-1","confirmNodeName":"cp-1","allowQuorumLoss":true`)))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	etcdStatus := decode(t, w)["status"].(map[string]any)["etcd"].(map[string]any)
	assert.InDelta(t, 1, etcdStatus["members"], 0)
	assert.InDelta(t, 0, etcdStatus["remaining"], 0)
	assert.Len(t, node.resets, 1)
	assert.True(t, node.quorumLossAllowed, "machined counts the members too, so it has to know")
}

func TestRebootErrors(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name   string
		answer error
		code   int
	}{
		{name: "the platform cannot reboot", answer: status.Error(codes.FailedPrecondition, "method is not supported in container mode"), code: http.StatusBadRequest},
		{name: "machined does not answer", answer: status.Error(codes.Unavailable, "connection refused"), code: http.StatusInternalServerError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			node := newNode(t, "worker-1", machine.TypeWorker)
			node.rebootErr = tc.answer

			body := `{"apiVersion":"node.heimdallos.dev/v1alpha1","kind":"Reboot","metadata":{"name":"reboot"},"spec":{"nodeName":"worker-1"}}`
			w := serve(t, NewServer(node, zaptest.NewLogger(t)), nodeRequest(http.MethodPost, "/apis/"+GroupVersion+"/reboots", "os:operator", body))

			assert.Equal(t, tc.code, w.Code, w.Body.String())
			assert.Contains(t, w.Body.String(), status.Convert(tc.answer).Message())
			assert.NotContains(t, w.Body.String(), "allowQuorumLoss", "it would not help")
		})
	}
}

func TestReboot(t *testing.T) {
	t.Parallel()

	node := newNode(t, "worker-1", machine.TypeWorker)
	s := NewServer(node, zaptest.NewLogger(t))
	path := "/apis/" + GroupVersion + "/reboots"
	body := `{"apiVersion":"node.heimdallos.dev/v1alpha1","kind":"Reboot","metadata":{"generateName":"reboot-"},"spec":{"nodeName":"worker-1","mode":"powercycle"}}`

	w := serve(t, s, nodeRequest(http.MethodPost, path, "os:reader", body))
	assert.Equal(t, http.StatusForbidden, w.Code)

	w = serve(t, s, nodeRequest(http.MethodPost, path, "os:operator", body))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	obj := decode(t, w)
	assert.True(t, strings.HasPrefix(obj["metadata"].(map[string]any)["name"].(string), "reboot-"))
	assert.Equal(t, "reboot-actor", obj["status"].(map[string]any)["actorID"])

	require.Len(t, node.reboots, 1)
	assert.Equal(t, machineapi.RebootRequest_POWERCYCLE, node.reboots[0].GetMode())
}

func TestRebootQuorum(t *testing.T) {
	t.Parallel()

	node := newNode(t, "cp-1", machine.TypeControlPlane)
	node.rebootErr = client.NewQuorumLossError("refusing to reboot: etcd would keep 1 of 3 members", "talosctl has a flag for it")

	s := NewServer(node, zaptest.NewLogger(t))
	path := "/apis/" + GroupVersion + "/reboots"
	body := `{"apiVersion":"node.heimdallos.dev/v1alpha1","kind":"Reboot","metadata":{},"spec":{"nodeName":"cp-1"%s}}`

	w := serve(t, s, nodeRequest(http.MethodPost, path, "os:operator", fmt.Sprintf(body, "")))
	require.Equal(t, http.StatusUnprocessableEntity, w.Code, w.Body.String())
	assert.Contains(t, decode(t, w)["message"],
		"spec.allowQuorumLoss: Forbidden: refusing to reboot: etcd would keep 1 of 3 members; set spec.allowQuorumLoss to true to reboot node cp-1 anyway")
	assert.Empty(t, node.reboots)

	w = serve(t, s, nodeRequest(http.MethodPost, path, "os:operator", fmt.Sprintf(body, `,"allowQuorumLoss":true`)))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	assert.Len(t, node.reboots, 1)
}

func TestImpersonatorRole(t *testing.T) {
	t.Parallel()

	node := newNode(t, "worker-1", machine.TypeWorker)
	s := NewServer(node, zaptest.NewLogger(t))
	path := "/apis/" + GroupVersion + "/resets"
	body := resetBody(`"nodeName":"worker-1","confirmNodeName":"worker-1"`)

	// a forwarded request without a role is refused
	w := serve(t, s, nodeRequest(http.MethodPost, path, "os:impersonator", body))
	assert.Equal(t, http.StatusUnauthorized, w.Code)

	// a control plane forwards a read with the reader role, which may not reset
	r := nodeRequest(http.MethodPost, path, "os:impersonator", body)
	r.Header.Set(headerForwardRole, "os:reader")

	w = serve(t, s, r)
	assert.Equal(t, http.StatusForbidden, w.Code)

	r = nodeRequest(http.MethodPost, path, "os:impersonator", body)
	r.Header.Set(headerForwardRole, "os:admin")

	w = serve(t, s, r)
	assert.Equal(t, http.StatusCreated, w.Code, w.Body.String())
}

// fakeCluster is a cluster API with one node and RBAC which lets only "admin" create resets.
func fakeCluster(nodeName string) kubernetes.Interface {
	client := fake.NewClientset(&corev1.Node{
		Name:   nodeName,
		Status: corev1.NodeStatus{Addresses: []corev1.NodeAddress{{Type: corev1.NodeInternalIP, Address: "172.20.0.2"}}},
	})

	client.PrependReactor("create", "subjectaccessreviews", func(action k8stesting.Action) (bool, runtime.Object, error) {
		review := action.(k8stesting.CreateAction).GetObject().(*authorizationv1.SubjectAccessReview)
		attrs := review.Spec.ResourceAttributes

		review.Status.Allowed = attrs.Verb != "create" || review.Spec.User == "admin"

		return true, review, nil
	})

	return client
}

func TestAggregated(t *testing.T) {
	t.Parallel()

	node := newNode(t, "cp-1", machine.TypeControlPlane)
	node.makeControlPlane(t, "cp-1", "cp-2", "cp-3")
	node.etcdMembers = []*machineapi.EtcdMember{
		{Id: 1, Hostname: "cp-1", ClientUrls: []string{"https://10.5.0.2:2379"}},
		{Id: 2, Hostname: "cp-2", ClientUrls: []string{"https://10.5.0.3:2379"}},
		{Id: 3, Hostname: "cp-3", ClientUrls: []string{"https://10.5.0.4:2379"}},
	}

	s := NewServer(node, zaptest.NewLogger(t))
	cluster := fakeCluster("cp-1")
	s.kubeClient = func(context.Context) (kubernetes.Interface, error) { return cluster, nil }

	w := serve(t, s, aggregatedRequest(http.MethodGet, "/apis/"+GroupVersion+"/nodeinfos", "reader", ""))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Len(t, decode(t, w)["items"], 1)

	w = serve(t, s, aggregatedRequest(http.MethodGet, "/apis/"+GroupVersion+"/etcdmembers", "reader", ""))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Len(t, decode(t, w)["items"], 3)

	w = serve(t, s, aggregatedRequest(http.MethodGet, "/apis/"+GroupVersion+"/linkstatuses?labelSelector=node.heimdallos.dev%2Fname%3Dcp-2", "reader", ""))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Empty(t, decode(t, w)["items"])

	// Kubernetes RBAC decides: a user without create on resets is refused before the node sees the request
	body := resetBody(`"nodeName":"cp-1","confirmNodeName":"cp-1"`)

	w = serve(t, s, aggregatedRequest(http.MethodPost, "/apis/"+GroupVersion+"/resets", "reader", body))
	require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Contains(t, decode(t, w)["message"], `user "reader" cannot create resets`)

	// the node still applies its own rules to an allowed user: one of three members leaves, which keeps quorum
	w = serve(t, s, aggregatedRequest(http.MethodPost, "/apis/"+GroupVersion+"/resets?dryRun=All", "admin", body))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	assert.Empty(t, node.resets)

	w = serve(t, s, aggregatedRequest(http.MethodPost, "/apis/"+GroupVersion+"/resets", "admin", resetBody(`"nodeName":"cp-9","confirmNodeName":"cp-9"`)))
	require.Equal(t, http.StatusUnprocessableEntity, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "spec.nodeName: Not found")

	// the request headers are trusted only from the front-proxy certificate
	r := aggregatedRequest(http.MethodGet, "/apis/"+GroupVersion+"/nodeinfos", "admin", "")
	r.TLS.PeerCertificates[0].Subject.CommonName = "someone-else"

	w = serve(t, s, r)
	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

// TestResetRefusedWhenAnotherMemberIsDown: a member whose node does not answer
// stays in the etcd member list, but it no longer counts for quorum.
func TestResetRefusedWhenAnotherMemberIsDown(t *testing.T) {
	t.Parallel()

	node := newNode(t, "cp-1", machine.TypeControlPlane)
	node.makeControlPlane(t, "cp-1", "cp-2", "cp-3")
	node.etcdMembers = []*machineapi.EtcdMember{
		{Id: 1, Hostname: "cp-1", ClientUrls: []string{"https://10.5.0.2:2379"}},
		{Id: 2, Hostname: "cp-2", ClientUrls: []string{"https://10.5.0.3:2379"}},
		{Id: 3, Hostname: "cp-3", ClientUrls: []string{"https://10.5.0.4:2379"}},
	}

	s := NewServer(node, zaptest.NewLogger(t))
	path := "/apis/" + GroupVersion + "/resets?dryRun=All"
	body := resetBody(`"nodeName":"cp-1","confirmNodeName":"cp-1"`)

	w := serve(t, s, nodeRequest(http.MethodPost, path, "os:admin", body))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	node.downURLs = []string{"https://10.5.0.3:2379"}

	w = serve(t, s, nodeRequest(http.MethodPost, path, "os:admin", body))
	require.Equal(t, http.StatusUnprocessableEntity, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "etcd would keep 1 of 3 members (cp-2 already does not answer)")
	assert.Empty(t, node.resets)
}

func TestNames(t *testing.T) {
	t.Parallel()

	name := objectName("worker-1", "inet4/10.5.0.1//1024")
	assert.Equal(t, "worker-1.inet4~10.5.0.1~~1024", name)

	id, ok := idOf("worker-1", name)
	assert.True(t, ok)
	assert.Equal(t, "inet4/10.5.0.1//1024", id)

	_, ok = idOf("worker-2", name)
	assert.False(t, ok)

	targets := []target{{Name: "node"}, {Name: "node.example.com"}}

	got, ok := targetOfName(targets, "node.example.com.eth0")
	assert.True(t, ok)
	assert.Equal(t, "node.example.com", got.Name)

	got, ok = targetOfName(targets, "node.eth0")
	assert.True(t, ok)
	assert.Equal(t, "node", got.Name)
}

func TestRegistrationObjects(t *testing.T) {
	t.Parallel()

	objects := registrationObjects([]byte("ca"))

	kinds := map[string]int{}
	for _, o := range objects {
		kinds[o.GetKind()]++
	}

	assert.Equal(t, map[string]int{"Service": 1, "APIService": 1, "ClusterRole": 3}, kinds)
	assert.Equal(t, "localhost", objects[0].Object["spec"].(map[string]any)["externalName"])
}

func (m *fakeMachine) ImageList(_ context.Context, inst *commonapi.ContainerdInstance) ([]*machineapi.ImageServiceListResponse, error) {
	m.mu.Lock()
	m.imageListCalls = append(m.imageListCalls, inst)
	m.mu.Unlock()

	return []*machineapi.ImageServiceListResponse{
		{Name: "docker.io/library/nginx:latest", Digest: "sha256:abc123"},
	}, nil
}

func TestRegistrationEtcdActionRoles(t *testing.T) {
	t.Parallel()

	for role, want := range map[string][]string{
		ClusterRoleReader:   nil,
		ClusterRoleOperator: {resourceEtcdAlarmDisarms},
		ClusterRoleAdmin:    {resourceEtcdAlarmDisarms, resourceEtcdForfeits},
	} {
		t.Run(role, func(t *testing.T) {
			t.Parallel()

			var got []string

			for _, resource := range []string{resourceEtcdAlarmDisarms, resourceEtcdForfeits} {
				if slices.Contains(createdBy(t, role), resource) {
					got = append(got, resource)
				}
			}

			assert.Equal(t, want, got)
		})
	}
}

// createdBy returns the resources on which a registered ClusterRole grants create.
func createdBy(t *testing.T, role string) []string {
	t.Helper()

	var resources []string

	for _, o := range registrationObjects([]byte("ca")) {
		if o.GetKind() != "ClusterRole" || o.GetName() != role {
			continue
		}

		rules, found, err := unstructured.NestedSlice(o.Object, "rules")
		require.NoError(t, err)
		require.True(t, found)

		for _, r := range rules {
			rule := r.(map[string]any) //nolint:forcetypeassert // a wrong type fails the test
			if slices.Contains(rule["verbs"].([]any), any("create")) {
				for _, resource := range rule["resources"].([]any) {
					resources = append(resources, resource.(string))
				}
			}
		}
	}

	return resources
}

func (m *fakeMachine) Dmesg(_ context.Context, _, _ bool) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader("[    0.000000] Booting the kernel\n")), nil
}

func (m *fakeMachine) PacketCapture(_ context.Context, req *machineapi.PacketCaptureRequest) (io.ReadCloser, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.captures = append(m.captures, req)

	return io.NopCloser(bytes.NewReader([]byte{0xd4, 0xc3, 0xb2, 0xa1})), nil
}
