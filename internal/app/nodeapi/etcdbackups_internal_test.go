// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package nodeapi

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap/zaptest"
	authorizationv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/siderolabs/talos/pkg/machinery/config/machine"
	runtimeres "github.com/siderolabs/talos/pkg/machinery/resources/runtime"
)

const etcdBackupsPath = "/apis/" + GroupVersion + "/etcdbackups"

func etcdBackupBody(spec string) string {
	return `{"apiVersion":"node.heimdallos.dev/v1alpha1","kind":"EtcdBackup","metadata":{},"spec":{` + spec + `}}`
}

// fakeClusterForBackups is a cluster API that lets only "operator" and "admin" create etcdbackups.
func fakeClusterForBackups(nodeName string) *fake.Clientset {
	client := fake.NewClientset(&corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: nodeName}, //nolint:modernize
		Status:     corev1.NodeStatus{Addresses: []corev1.NodeAddress{{Type: corev1.NodeInternalIP, Address: "172.20.0.2"}}},
	})

	client.PrependReactor("create", "subjectaccessreviews", func(action k8stesting.Action) (bool, runtime.Object, error) {
		review := action.(k8stesting.CreateAction).GetObject().(*authorizationv1.SubjectAccessReview)
		attrs := review.Spec.ResourceAttributes
		user := review.Spec.User

		switch {
		case attrs.Verb != "create":
			review.Status.Allowed = true
		case user == "operator" || user == "admin":
			review.Status.Allowed = true
		default:
			review.Status.Allowed = false
			review.Status.Reason = "user cannot create etcdbackups"
		}

		return true, review, nil
	})

	return client
}

// ---- RBAC / validation ----

func TestEtcdBackupRefusesInvalidRequests(t *testing.T) {
	t.Parallel()

	valid := `"nodeName":"cp-1","manual":true`

	for _, tc := range []struct {
		name    string
		role    string
		spec    string
		status  int
		message string
	}{
		{"a reader may not trigger a backup", "os:reader", valid, http.StatusForbidden, ""},
		{"the node must be named", "os:operator", `"manual":true`, http.StatusUnprocessableEntity, "spec.nodeName"},
		{"manual must be true", "os:operator", `"nodeName":"cp-1","manual":false`, http.StatusUnprocessableEntity, "must be true"},
		{"the node must be the one the request reached", "os:operator", `"nodeName":"worker-1","manual":true`, http.StatusUnprocessableEntity, "send it to that node"},
		{"a worker node rejects the request", "os:operator", valid, http.StatusUnprocessableEntity, "control-plane"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			nodeType := machine.TypeControlPlane
			nodeName := "cp-1"

			if tc.name == "a worker node rejects the request" {
				nodeType = machine.TypeWorker
				nodeName = "cp-1" // still named cp-1 to pass checkTarget
			}

			node := newNode(t, nodeName, nodeType)
			s := NewServer(node, zaptest.NewLogger(t))
			w := serve(t, s, nodeRequest(http.MethodPost, etcdBackupsPath, tc.role, etcdBackupBody(tc.spec)))

			require.Equal(t, tc.status, w.Code, w.Body.String())

			if tc.message != "" {
				assert.Contains(t, w.Body.String(), tc.message)
			}
		})
	}
}

// ---- admin can trigger a backup ----

func TestEtcdBackupAdminCanCreate(t *testing.T) {
	t.Parallel()

	node := newNode(t, "cp-1", machine.TypeControlPlane)
	s := NewServer(node, zaptest.NewLogger(t))
	body := etcdBackupBody(`"nodeName":"cp-1","manual":true`)

	w := serve(t, s, nodeRequest(http.MethodPost, etcdBackupsPath, "os:admin", body))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	out := decode(t, w)
	assert.Equal(t, PhaseAccepted, out["status"].(map[string]any)["phase"])
}

// ---- dry-run ----

func TestEtcdBackupDryRun(t *testing.T) {
	t.Parallel()

	node := newNode(t, "cp-1", machine.TypeControlPlane)
	s := NewServer(node, zaptest.NewLogger(t))
	body := etcdBackupBody(`"nodeName":"cp-1","manual":true`)

	w := serve(t, s, nodeRequest(http.MethodPost, etcdBackupsPath+"?dryRun=All", "os:operator", body))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	out := decode(t, w)
	assert.Equal(t, PhaseDryRun, out["status"].(map[string]any)["phase"])

	// dry-run must not create a backup request resource
	ctx := t.Context()
	_, err := node.st.Get(ctx, runtimeres.NewEtcdBackupRequest().Metadata())
	assert.Error(t, err, "dry-run must not create EtcdBackupRequest")
}

// ---- create triggers backup ----

func TestEtcdBackupCreate(t *testing.T) {
	t.Parallel()

	node := newNode(t, "cp-1", machine.TypeControlPlane)
	s := NewServer(node, zaptest.NewLogger(t))
	body := etcdBackupBody(`"nodeName":"cp-1","manual":true`)

	w := serve(t, s, nodeRequest(http.MethodPost, etcdBackupsPath, "os:operator", body))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	out := decode(t, w)
	status := out["status"].(map[string]any)
	assert.Equal(t, PhaseAccepted, status["phase"])
	assert.Equal(t, "cp-1", status["node"])

	// The backup request resource must have the manual flag set.
	ctx := t.Context()
	req, err := node.st.Get(ctx, runtimeres.NewEtcdBackupRequest().Metadata())
	require.NoError(t, err)
	assert.True(t, req.(*runtimeres.EtcdBackupRequest).TypedSpec().Manual)
}

// ---- aggregated (through cluster API) ----

func TestEtcdBackupAggregated(t *testing.T) {
	t.Parallel()

	node := newNode(t, "cp-1", machine.TypeControlPlane)
	node.makeControlPlane(t, "cp-1")
	s := NewServer(node, zaptest.NewLogger(t))

	cluster := fakeClusterForBackups("cp-1")
	s.kubeClient = func(_ context.Context) (kubernetes.Interface, error) { return cluster, nil }

	body := etcdBackupBody(`"nodeName":"cp-1","manual":true`)

	// reader cannot create through cluster API
	w := serve(t, s, aggregatedRequest(http.MethodPost, etcdBackupsPath, "reader", body))
	require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "cannot create etcdbackups")

	// operator can create through cluster API
	w = serve(t, s, aggregatedRequest(http.MethodPost, etcdBackupsPath, "operator", body))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
}

// ---- list ----

func TestEtcdBackupList(t *testing.T) {
	t.Parallel()

	node := newNode(t, "cp-1", machine.TypeControlPlane)
	s := NewServer(node, zaptest.NewLogger(t))

	// Seed two status resources.
	ctx := t.Context()

	for i, id := range []string{"cp-1.2025-07-14t06-00-00z", "cp-1.2025-07-14t12-00-00z"} {
		status := runtimeres.NewEtcdBackupStatus(id)
		status.TypedSpec().Node = "cp-1"
		status.TypedSpec().Phase = runtimeres.EtcdBackupPhaseSucceeded
		status.TypedSpec().SizeBytes = int64((i + 1) * 1024 * 1024)
		status.TypedSpec().StartedAt = time.Date(2025, 7, 14, 6+i*6, 0, 0, 0, time.UTC)
		require.NoError(t, node.st.Create(ctx, status))
	}

	w := serve(t, s, nodeRequest(http.MethodGet, etcdBackupsPath, "os:reader", ""))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	items := decode(t, w)["items"].([]any)
	assert.Len(t, items, 2)

	// Names come from the COSI resource IDs.
	names := []string{
		items[0].(map[string]any)["metadata"].(map[string]any)["name"].(string),
		items[1].(map[string]any)["metadata"].(map[string]any)["name"].(string),
	}
	assert.Contains(t, names, "cp-1.2025-07-14t06-00-00z")
	assert.Contains(t, names, "cp-1.2025-07-14t12-00-00z")
}
