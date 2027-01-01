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

	"github.com/siderolabs/talos/pkg/machinery/config/machine"
	runtimeres "github.com/siderolabs/talos/pkg/machinery/resources/runtime"
)

const etcdBackupsPath = "/apis/" + GroupVersion + "/etcdbackups"

func etcdBackupBody(spec string) string {
	return `{"apiVersion":"node.heimdallos.dev/v1alpha1","kind":"EtcdBackup","metadata":{},"spec":{` + spec + `}}`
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
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			node := newNode(t, "cp-1", machine.TypeControlPlane)
			s := NewServer(node, zaptest.NewLogger(t))
			w := serve(t, s, nodeRequest(http.MethodPost, etcdBackupsPath, tc.role, etcdBackupBody(tc.spec)))
			assert.Equal(t, tc.status, w.Code, w.Body.String())

			if tc.message != "" {
				assert.Contains(t, w.Body.String(), tc.message)
			}
		})
	}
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
	status := out["status"].(map[string]any)
	assert.Equal(t, PhaseDryRun, status["phase"])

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

// ---- fakeMachine must implement the EtcdBackupRequest state ----

func (m *fakeMachine) EtcdBackupRequestState() func(context.Context) (bool, error) {
	return func(ctx context.Context) (bool, error) {
		req, err := m.st.Get(ctx, runtimeres.NewEtcdBackupRequest().Metadata())
		if err != nil {
			return false, nil //nolint:nilerr
		}

		return req.(*runtimeres.EtcdBackupRequest).TypedSpec().Manual, nil
	}
}
