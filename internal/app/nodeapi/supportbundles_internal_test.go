// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package nodeapi

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/cosi-project/runtime/api/v1alpha1"
	"github.com/cosi-project/runtime/pkg/state"
	"github.com/cosi-project/runtime/pkg/state/protobuf/server"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap/zaptest"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/protobuf/types/known/emptypb"
	"k8s.io/client-go/kubernetes"

	"github.com/siderolabs/talos/pkg/machinery/api/common"
	machineapi "github.com/siderolabs/talos/pkg/machinery/api/machine"
	"github.com/siderolabs/talos/pkg/machinery/client"
	"github.com/siderolabs/talos/pkg/machinery/config/machine"
)

const archivePath = "/apis/" + GroupVersion + "/supportbundles/worker-1/archive"

// newBundleNode builds the node worker-1, whose support bundle is written by write.
func newBundleNode(t *testing.T, write func(w io.Writer) error) *Server {
	t.Helper()

	node := newNode(t, "worker-1", machine.TypeWorker)
	node.supportBundle = write

	s := NewServer(node, zaptest.NewLogger(t))
	cluster := fakeCluster("worker-1")
	s.kubeClient = func(context.Context) (kubernetes.Interface, error) { return cluster, nil }

	return s
}

func writeArchive(w io.Writer) error {
	_, err := io.WriteString(w, "archive")

	return err
}

func TestSupportBundleNeedsTheOperatorRole(t *testing.T) {
	t.Parallel()

	s := newBundleNode(t, writeArchive)

	for name, tc := range map[string]struct {
		request *http.Request
		code    int
	}{
		"reader":   {nodeRequest(http.MethodGet, archivePath, "os:reader", ""), http.StatusForbidden},
		"operator": {nodeRequest(http.MethodGet, archivePath, "os:operator", ""), http.StatusOK},
		// the fake cluster lets everybody get and only "admin" create, like the reader role
		"reader of the cluster": {aggregatedRequest(http.MethodGet, archivePath, "reader", ""), http.StatusForbidden},
		"admin of the cluster":  {aggregatedRequest(http.MethodGet, archivePath, "admin", ""), http.StatusOK},
	} {
		w := serve(t, s, tc.request)
		assert.Equal(t, tc.code, w.Code, "%s: %s", name, w.Body.String())

		if tc.code == http.StatusOK {
			assert.Equal(t, "archive", w.Body.String(), name)
			assert.Equal(t, "application/zip", w.Header().Get("Content-Type"), name)
		}
	}
}

func TestSupportBundleRefusals(t *testing.T) {
	t.Parallel()

	s := newBundleNode(t, writeArchive)
	path := "/apis/" + GroupVersion + "/supportbundles"

	for name, tc := range map[string]struct {
		method, path string
		code         int
	}{
		"another node": {http.MethodGet, path + "/worker-2/archive", http.StatusNotFound},
		"create":       {http.MethodPost, path, http.StatusMethodNotAllowed},
		"list":         {http.MethodGet, path, http.StatusMethodNotAllowed},
		"log":          {http.MethodGet, path + "/worker-1/log", http.StatusNotFound},
	} {
		w := serve(t, s, nodeRequest(tc.method, tc.path, "os:admin", ""))
		assert.Equal(t, tc.code, w.Code, "%s: %s", name, w.Body.String())
	}
}

func TestSupportBundleErrorBeforeTheArchiveIsAnHTTPError(t *testing.T) {
	t.Parallel()

	s := newBundleNode(t, func(io.Writer) error { return errors.New("machined is gone") })

	w := serve(t, s, nodeRequest(http.MethodGet, archivePath, "os:admin", ""))
	assert.Equal(t, http.StatusInternalServerError, w.Code)
	assert.Equal(t, "application/json", w.Header().Get("Content-Type"))
	assert.Contains(t, decode(t, w)["message"], "machined is gone")
}

func TestSupportBundleErrorInTheArchiveCutsTheConnection(t *testing.T) {
	t.Parallel()

	s := newBundleNode(t, func(w io.Writer) error {
		return errors.Join(writeArchive(w), errors.New("the rest is missing"))
	})

	assert.PanicsWithError(t, http.ErrAbortHandler.Error(), func() {
		serve(t, s, nodeRequest(http.MethodGet, archivePath, "os:admin", ""))
	})
}

// TestForwardedAnswerThatBreaksOffCutsTheConnection: without this, a client would take the part of an
// archive that arrived from the other node for the whole one.
func TestForwardedAnswerThatBreaksOffCutsTheConnection(t *testing.T) {
	t.Parallel()

	body := io.MultiReader(strings.NewReader("PK"), iotest.ErrReader(io.ErrUnexpectedEOF))

	assert.PanicsWithError(t, http.ErrAbortHandler.Error(), func() {
		copyResponse(httptest.NewRecorder(), &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(body)})
	})
}

// brokenNode is machined on a node where the container runtime doesn't answer, and neither does
// the log of etcd. Its services have no health, which the collectors don't expect, and calls it
// doesn't implement fail.
type brokenNode struct {
	machineapi.UnimplementedMachineServiceServer
}

func (brokenNode) Containers(context.Context, *machineapi.ContainersRequest) (*machineapi.ContainersResponse, error) {
	return nil, errors.New("containerd does not answer")
}

func (brokenNode) ServiceList(context.Context, *emptypb.Empty) (*machineapi.ServiceListResponse, error) {
	return &machineapi.ServiceListResponse{Messages: []*machineapi.ServiceList{
		{Services: []*machineapi.ServiceInfo{{Id: "etcd"}, {Id: "kubelet"}}},
	}}, nil
}

func (brokenNode) Logs(req *machineapi.LogsRequest, stream machineapi.MachineService_LogsServer) error {
	if req.GetId() == "etcd" {
		<-stream.Context().Done()

		return stream.Context().Err()
	}

	return stream.Send(&common.Data{Bytes: []byte("log of " + req.GetId())})
}

// connectTo returns a client of machined on a socket of its own, with the COSI state st.
func connectTo(t *testing.T, machined machineapi.MachineServiceServer, st state.State) *client.Client {
	t.Helper()

	// the path of a socket is limited to about 100 bytes, and t.TempDir() is longer than that on a Mac
	dir, err := os.MkdirTemp("", "nodeapi") //nolint:usetesting
	require.NoError(t, err)

	t.Cleanup(func() { os.RemoveAll(dir) }) //nolint:errcheck

	socket := filepath.Join(dir, "machined.sock")

	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "unix", socket)
	require.NoError(t, err)

	srv := grpc.NewServer()
	machineapi.RegisterMachineServiceServer(srv, machined)
	v1alpha1.RegisterStateServer(srv, server.NewState(st))

	go srv.Serve(listener) //nolint:errcheck

	t.Cleanup(srv.Stop)

	c, err := client.New(t.Context(),
		client.WithUnixSocket(socket),
		client.WithGRPCDialOptions(grpc.WithTransportCredentials(insecure.NewCredentials())),
	)
	require.NoError(t, err)

	t.Cleanup(func() { c.Close() }) //nolint:errcheck

	return c
}

func TestSupportBundleOfABrokenNodeListsWhatIsMissing(t *testing.T) {
	t.Parallel()

	c := connectTo(t, brokenNode{}, newNode(t, "worker-1", machine.TypeWorker).st)

	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()

	var buf bytes.Buffer

	require.NoError(t, writeSupportBundle(ctx, c, "worker-1", &buf))

	archive, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	require.NoError(t, err)

	files := map[string]string{}

	for _, f := range archive.File {
		r, err := f.Open()
		require.NoError(t, err)

		data, err := io.ReadAll(r)
		require.NoError(t, err)

		files[f.Name] = string(data)
	}

	assert.Equal(t, "log of kubelet", files["worker-1/service-logs/kubelet.log"])
	assert.Contains(t, files["worker-1/resources/linkstatuses.net.talos.dev.yaml"], "eth0")
	assert.NotContains(t, files, "worker-1/service-logs/etcd.log")

	missing := files["worker-1/errors.txt"]
	assert.Contains(t, missing, "containerd does not answer")
	assert.Contains(t, missing, "collect etcd.log: ")
	assert.Contains(t, missing, "collect processes: ")
	assert.Contains(t, missing, "collect kubelet.state: the collector panicked")
	assert.NotContains(t, missing, "kubelet.log")
}

func TestSupportBundleFailsWhenTheArchiveCannotBeWritten(t *testing.T) {
	t.Parallel()

	c := connectTo(t, machineapi.UnimplementedMachineServiceServer{}, newNode(t, "worker-1", machine.TypeWorker).st)

	reader, writer := io.Pipe()
	require.NoError(t, reader.Close())

	require.ErrorIs(t, writeSupportBundle(t.Context(), c, "worker-1", writer), io.ErrClosedPipe)
}
