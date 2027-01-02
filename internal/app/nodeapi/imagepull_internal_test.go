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

	"github.com/siderolabs/talos/pkg/machinery/api/common"
	"github.com/siderolabs/talos/pkg/machinery/config/machine"
)

func ipBody(spec string) string {
	return `{"apiVersion":"node.heimdallos.dev/v1alpha1","kind":"ImagePull","metadata":{},"spec":{` + spec + `}}`
}

func TestImagePullAccepted(t *testing.T) {
	t.Parallel()

	node := newNode(t, "worker-1", machine.TypeWorker)
	s := NewServer(node, zaptest.NewLogger(t))

	w := serve(t, s, nodeRequest(http.MethodPost,
		"/apis/"+GroupVersion+"/imagepulls", "os:operator",
		ipBody(`"nodeName":"worker-1","image":"docker.io/library/nginx:1.25"`)))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	body := decode(t, w)
	assert.Equal(t, "Accepted", body["status"].(map[string]any)["phase"])
}

func TestImagePullDryRun(t *testing.T) {
	t.Parallel()

	node := newNode(t, "worker-1", machine.TypeWorker)
	s := NewServer(node, zaptest.NewLogger(t))

	w := serve(t, s, nodeRequest(http.MethodPost,
		"/apis/"+GroupVersion+"/imagepulls?dryRun=All", "os:operator",
		ipBody(`"nodeName":"worker-1","image":"docker.io/library/nginx:1.25"`)))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	assert.Equal(t, "DryRun", decode(t, w)["status"].(map[string]any)["phase"])
}

func TestImagePullRefusesEmptyImage(t *testing.T) {
	t.Parallel()

	node := newNode(t, "worker-1", machine.TypeWorker)
	s := NewServer(node, zaptest.NewLogger(t))

	w := serve(t, s, nodeRequest(http.MethodPost,
		"/apis/"+GroupVersion+"/imagepulls", "os:operator",
		ipBody(`"nodeName":"worker-1"`)))
	assert.Equal(t, http.StatusUnprocessableEntity, w.Code)
}

func TestImagePullRefusesInvalidNamespace(t *testing.T) {
	t.Parallel()

	node := newNode(t, "worker-1", machine.TypeWorker)
	s := NewServer(node, zaptest.NewLogger(t))

	w := serve(t, s, nodeRequest(http.MethodPost,
		"/apis/"+GroupVersion+"/imagepulls", "os:operator",
		ipBody(`"nodeName":"worker-1","image":"docker.io/library/nginx:1.25","namespace":"bad"`)))
	assert.Equal(t, http.StatusUnprocessableEntity, w.Code)
}

func (m *fakeMachine) PullImage(_ context.Context, inst *common.ContainerdInstance, ref string) error {
	time.Sleep(m.pullDelay)

	m.mu.Lock()
	defer m.mu.Unlock()

	m.pulls = append(m.pulls, imagePullCall{inst.GetDriver(), inst.GetNamespace(), ref})

	return m.pullErr
}

type imagePullCall struct {
	driver    common.ContainerDriver
	namespace common.ContainerdNamespace
	ref       string
}

func (m *fakeMachine) pullCalls() []imagePullCall {
	m.mu.Lock()
	defer m.mu.Unlock()

	return append([]imagePullCall(nil), m.pulls...)
}

func TestImagePullGoesToTheContainerdOfTheNamespace(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		spec string
		want imagePullCall
	}{
		"cri by default": {"", imagePullCall{common.ContainerDriver_CRI, common.ContainerdNamespace_NS_CRI, "nginx:1.25"}},
		"system":         {`,"namespace":"system"`, imagePullCall{common.ContainerDriver_CRI, common.ContainerdNamespace_NS_SYSTEM, "nginx:1.25"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			node := newNode(t, "worker-1", machine.TypeWorker)
			s := NewServer(node, zaptest.NewLogger(t))

			w := serve(t, s, nodeRequest(http.MethodPost, "/apis/"+GroupVersion+"/imagepulls", "os:operator",
				ipBody(`"nodeName":"worker-1","image":"nginx:1.25"`+test.spec)))
			require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
			assert.Equal(t, []imagePullCall{test.want}, node.pullCalls())
		})
	}
}

func TestImagePullThatFailsIsReported(t *testing.T) {
	t.Parallel()

	node := newNode(t, "worker-1", machine.TypeWorker)
	node.pullErr = errors.New("no such tag")
	s := NewServer(node, zaptest.NewLogger(t))

	w := serve(t, s, nodeRequest(http.MethodPost, "/apis/"+GroupVersion+"/imagepulls", "os:operator",
		ipBody(`"nodeName":"worker-1","image":"nginx:missing"`)))
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "no such tag")
}

func TestImagePullSlow(t *testing.T) { //nolint:paralleltest // changes imagePullAnswerTimeout
	saved := imagePullAnswerTimeout
	imagePullAnswerTimeout = 50 * time.Millisecond

	t.Cleanup(func() { imagePullAnswerTimeout = saved })

	node := newNode(t, "worker-1", machine.TypeWorker)
	node.pullDelay = 300 * time.Millisecond
	s := NewServer(node, zaptest.NewLogger(t))

	w := serve(t, s, nodeRequest(http.MethodPost, "/apis/"+GroupVersion+"/imagepulls", "os:operator",
		ipBody(`"nodeName":"worker-1","image":"nginx:1.25"`)))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "is still pulling")
	assert.Empty(t, node.pullCalls())

	assert.Eventually(t, func() bool { return len(node.pullCalls()) == 1 }, 5*time.Second, 20*time.Millisecond)
}
