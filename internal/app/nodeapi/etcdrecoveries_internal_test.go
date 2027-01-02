// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package nodeapi

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"testing"
	"testing/iotest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap/zaptest"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"k8s.io/client-go/kubernetes"

	machineapi "github.com/siderolabs/talos/pkg/machinery/api/machine"
	"github.com/siderolabs/talos/pkg/machinery/config/machine"
	"github.com/siderolabs/talos/pkg/machinery/resources/etcd"
)

const (
	recoveriesPath = "/apis/" + GroupVersion + "/etcdrecoveries"
	uploadPath     = recoveriesPath + "/cp-1/snapshot"
)

func recoveryBody(spec string) string {
	return `{"apiVersion":"node.heimdallos.dev/v1alpha1","kind":"EtcdRecovery","metadata":{"name":"r1"},"spec":{` + spec + `}}`
}

// newRecoveryNode builds the control plane node cp-1 whose etcd is in the phase.
func newRecoveryNode(t *testing.T, phase etcd.MembershipPhase, memberID string) (*fakeMachine, *Server) {
	t.Helper()

	node := newNode(t, "cp-1", machine.TypeControlPlane)

	membership := etcd.NewMembershipStatus()
	membership.TypedSpec().Phase = phase
	membership.TypedSpec().MemberID = memberID
	require.NoError(t, node.st.Create(t.Context(), membership))

	return node, NewServer(node, zaptest.NewLogger(t))
}

// uploadRequest builds an upload from an administrator who is connected to the node directly.
func uploadRequest(body io.Reader) *http.Request {
	r := nodeRequest(http.MethodPost, uploadPath, "os:admin", "")
	r.Body = io.NopCloser(body)

	return r
}

func TestSnapshotUploadPassesTheWholeBodyToMachined(t *testing.T) {
	t.Parallel()

	node, s := newRecoveryNode(t, etcd.MembershipPhaseJoining, "")

	// larger than the objects this API accepts
	snapshot := bytes.Repeat([]byte("etcd"), maxBodySize)

	w := serve(t, s, uploadRequest(bytes.NewReader(snapshot)))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	assert.Contains(t, decode(t, w)["message"], "stored the etcd snapshot of 4194304 bytes")

	require.Len(t, node.snapshots, 1)
	assert.True(t, bytes.Equal(snapshot, node.snapshots[0]), "the snapshot must arrive unchanged")
	assert.Empty(t, node.recoveries, "an upload must not start etcd")
}

func TestSnapshotUploadRefusals(t *testing.T) {
	t.Parallel()

	node, s := newRecoveryNode(t, etcd.MembershipPhaseJoining, "")

	otherNode := nodeRequest(http.MethodPost, recoveriesPath+"/cp-2/snapshot", "os:admin", "data")
	dryRun := nodeRequest(http.MethodPost, uploadPath+"?dryRun=All", "os:admin", "data")
	brokenOff := uploadRequest(io.MultiReader(bytes.NewReader(make([]byte, maxBodySize)), iotest.ErrReader(io.ErrUnexpectedEOF)))

	for name, tc := range map[string]struct {
		request *http.Request
		code    int
		message string
	}{
		"longer path":  {nodeRequest(http.MethodPost, uploadPath+"/more", "os:admin", "data"), http.StatusNotFound, "not found"},
		"empty body":   {uploadRequest(http.NoBody), http.StatusBadRequest, "no snapshot in its body"},
		"broken off":   {brokenOff, http.StatusBadRequest, "unexpected EOF"},
		"another node": {otherNode, http.StatusBadRequest, `this request reached node "cp-1"`},
		"dry run":      {dryRun, http.StatusBadRequest, "has no dry run"},
		"read":         {nodeRequest(http.MethodGet, uploadPath, "os:admin", ""), http.StatusMethodNotAllowed, ""},
		"operator":     {nodeRequest(http.MethodPost, uploadPath, "os:operator", "data"), http.StatusForbidden, "os:admin"},
	} {
		w := serve(t, s, tc.request)
		assert.Equal(t, tc.code, w.Code, "%s: %s", name, w.Body.String())
		assert.Contains(t, decode(t, w)["message"], tc.message, name)
	}

	assert.Empty(t, node.snapshots)
}

func TestEtcdRecoveryStartsEtcdFromTheSnapshot(t *testing.T) {
	t.Parallel()

	node, s := newRecoveryNode(t, etcd.MembershipPhaseJoining, "")

	for _, tc := range []struct {
		query string
		spec  string
		phase string
		calls []bool
	}{
		{"?dryRun=All", `"nodeName":"cp-1","confirmNodeName":"cp-1"`, PhaseDryRun, nil},
		{"", `"nodeName":"cp-1","confirmNodeName":"cp-1"`, PhaseAccepted, []bool{false}},
		{"", `"nodeName":"cp-1","confirmNodeName":"cp-1","skipHashCheck":true`, PhaseAccepted, []bool{false, true}},
	} {
		w := serve(t, s, nodeRequest(http.MethodPost, recoveriesPath+tc.query, "os:admin", recoveryBody(tc.spec)))
		require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
		assert.Equal(t, tc.phase, decode(t, w)["status"].(map[string]any)["phase"])
		assert.Equal(t, tc.calls, node.recoveries)
	}
}

func TestEtcdRecoveryRefusals(t *testing.T) {
	t.Parallel()

	node, s := newRecoveryNode(t, etcd.MembershipPhaseJoining, "")

	for name, tc := range map[string]struct {
		role    string
		spec    string
		code    int
		message string
	}{
		"no confirmation":    {"os:admin", `"nodeName":"cp-1"`, http.StatusUnprocessableEntity, "the recovery starts a new etcd cluster on that node"},
		"wrong confirmation": {"os:admin", `"nodeName":"cp-1","confirmNodeName":"cp-2"`, http.StatusUnprocessableEntity, `Invalid value: "cp-2"`},
		"another node":       {"os:admin", `"nodeName":"cp-2","confirmNodeName":"cp-2"`, http.StatusUnprocessableEntity, `this request reached node "cp-1"`},
		"misspelled field":   {"os:admin", `"nodeName":"cp-1","confirmNodename":"cp-1"`, http.StatusBadRequest, "confirmNodename"},
		"operator":           {"os:operator", `"nodeName":"cp-1","confirmNodeName":"cp-1"`, http.StatusForbidden, "os:admin"},
	} {
		w := serve(t, s, nodeRequest(http.MethodPost, recoveriesPath, tc.role, recoveryBody(tc.spec)))
		assert.Equal(t, tc.code, w.Code, "%s: %s", name, w.Body.String())
		assert.Contains(t, decode(t, w)["message"], tc.message, name)
	}

	assert.Empty(t, node.recoveries)
}

func TestEtcdRecoveryNeedsANodeWithoutEtcdData(t *testing.T) {
	t.Parallel()

	body := recoveryBody(`"nodeName":"cp-1","confirmNodeName":"cp-1"`)

	refused := func(t *testing.T, node *fakeMachine, s *Server, message string) {
		t.Helper()

		for _, query := range []string{"", "?dryRun=All"} {
			w := serve(t, s, nodeRequest(http.MethodPost, recoveriesPath+query, "os:admin", body))
			assert.Equal(t, http.StatusUnprocessableEntity, w.Code, w.Body.String())
			assert.Contains(t, decode(t, w)["message"], message)
		}

		assert.Empty(t, node.recoveries)
	}

	node, s := newRecoveryNode(t, etcd.MembershipPhaseMember, etcd.FormatMemberID(1))
	refused(t, node, s, "in the phase member")

	// a learner that was interrupted is joining again, but its data is still there
	node, s = newRecoveryNode(t, etcd.MembershipPhaseJoining, etcd.FormatMemberID(1))
	refused(t, node, s, "EPHEMERAL")

	worker := newNode(t, "cp-1", machine.TypeWorker)
	refused(t, worker, NewServer(worker, zaptest.NewLogger(t)), "does not run etcd")
}

func TestEtcdRecoveryIsRefusedThroughKubeAPIServer(t *testing.T) {
	t.Parallel()

	node, s := newRecoveryNode(t, etcd.MembershipPhaseJoining, "")
	cluster := fakeCluster("cp-1")
	s.kubeClient = func(context.Context) (kubernetes.Interface, error) { return cluster, nil }

	for path, body := range map[string]string{
		recoveriesPath: recoveryBody(`"nodeName":"cp-1","confirmNodeName":"cp-1"`),
		uploadPath:     "data",
	} {
		w := serve(t, s, aggregatedRequest(http.MethodPost, path, "admin", body))
		assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
		assert.Contains(t, decode(t, w)["message"], "a second etcd cluster")
	}

	assert.Empty(t, node.snapshots)
	assert.Empty(t, node.recoveries)
}

// snapshotReceiver is the part of machined that takes an etcd snapshot.
type snapshotReceiver struct {
	machineapi.UnimplementedMachineServiceServer

	refusal error
	// result is the data that arrived and the error the stream ended with
	result chan receivedSnapshot
}

type receivedSnapshot struct {
	data []byte
	err  error
}

func (r *snapshotReceiver) EtcdRecover(stream machineapi.MachineService_EtcdRecoverServer) error {
	if r.refusal != nil {
		return r.refusal
	}

	var got receivedSnapshot

	for {
		msg, err := stream.Recv()
		if err != nil {
			got.err = err

			break
		}

		got.data = append(got.data, msg.GetBytes()...)
	}

	r.result <- got

	if !errors.Is(got.err, io.EOF) {
		return got.err
	}

	return stream.SendAndClose(&machineapi.EtcdRecoverResponse{Messages: []*machineapi.EtcdRecover{{}}})
}

// connect returns nodeapi's connection to machined over a real gRPC connection in memory.
func (r *snapshotReceiver) connect(t *testing.T) *machinedSocket {
	t.Helper()

	r.result = make(chan receivedSnapshot, 1)
	listener := bufconn.Listen(1 << 20)
	server := grpc.NewServer()
	machineapi.RegisterMachineServiceServer(server, r)

	go server.Serve(listener) //nolint:errcheck

	t.Cleanup(server.Stop)

	conn, err := grpc.NewClient("passthrough:///machined",
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return listener.DialContext(ctx) }),
	)
	require.NoError(t, err)

	t.Cleanup(func() { conn.Close() }) //nolint:errcheck

	return &machinedSocket{machine: machineapi.NewMachineServiceClient(conn)}
}

// received waits for the end of the upload on the side of machined.
func (r *snapshotReceiver) received(t *testing.T) receivedSnapshot {
	t.Helper()

	select {
	case got := <-r.result:
		return got
	case <-time.After(10 * time.Second):
		require.Fail(t, "the upload did not end on the side of machined")

		return receivedSnapshot{}
	}
}

func TestMachinedSocketUploadsTheWholeSnapshot(t *testing.T) {
	t.Parallel()

	machined := &snapshotReceiver{}
	snapshot := bytes.Repeat([]byte("etcd"), 1<<20)

	size, err := machined.connect(t).UploadEtcdSnapshot(t.Context(), bytes.NewReader(snapshot))
	require.NoError(t, err)
	assert.EqualValues(t, len(snapshot), size)

	got := machined.received(t)
	require.ErrorIs(t, got.err, io.EOF)
	assert.True(t, bytes.Equal(snapshot, got.data), "the snapshot must arrive unchanged")
}

// machined keeps what it has when the stream ends with io.EOF, so a broken upload must not end
// that way.
func TestMachinedSocketCancelsAnUploadThatBreaksOff(t *testing.T) {
	t.Parallel()

	machined := &snapshotReceiver{}
	brokenOff := io.MultiReader(bytes.NewReader(make([]byte, 1<<20)), iotest.ErrReader(io.ErrUnexpectedEOF))

	_, err := machined.connect(t).UploadEtcdSnapshot(t.Context(), brokenOff)
	require.ErrorIs(t, err, io.ErrUnexpectedEOF)

	assert.Equal(t, codes.Canceled, status.Code(machined.received(t).err))
}

func TestMachinedSocketReportsWhyAnUploadWasRefused(t *testing.T) {
	t.Parallel()

	machined := &snapshotReceiver{refusal: status.Error(codes.FailedPrecondition, "etcd service is not ready for recovery yet")}

	_, err := machined.connect(t).UploadEtcdSnapshot(t.Context(), bytes.NewReader(make([]byte, 8<<20)))
	require.ErrorContains(t, err, "etcd service is not ready for recovery yet")
}
