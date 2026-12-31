// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package nodeapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/siderolabs/go-kubernetes/kubernetes/ssa"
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

	k8sup "github.com/siderolabs/talos/pkg/cluster/kubernetes"
	"github.com/siderolabs/talos/pkg/machinery/config/machine"
	"github.com/siderolabs/talos/pkg/machinery/constants"
)

// fakeUpgrader stands for pkg/cluster/kubernetes: it reports a version and records the upgrades
// it is asked for. upgrade decides what an upgrade does; without it an upgrade succeeds at once.
type fakeUpgrader struct {
	lowest  string
	upgrade func(ctx context.Context, options k8sup.UpgradeOptions) error

	mu      sync.Mutex
	options []k8sup.UpgradeOptions
	closed  int
}

func (u *fakeUpgrader) LowestVersion(context.Context, io.Writer) (string, error) {
	return u.lowest, nil
}

func (u *fakeUpgrader) Upgrade(ctx context.Context, options k8sup.UpgradeOptions) error {
	u.mu.Lock()
	u.options = append(u.options, options)
	u.mu.Unlock()

	if u.upgrade == nil {
		return nil
	}

	return u.upgrade(ctx, options)
}

func (u *fakeUpgrader) Close() error {
	u.mu.Lock()
	defer u.mu.Unlock()

	u.closed++

	return nil
}

func (u *fakeUpgrader) calls() []k8sup.UpgradeOptions {
	u.mu.Lock()
	defer u.mu.Unlock()

	return append([]k8sup.UpgradeOptions(nil), u.options...)
}

// upgradeTestCluster is a cluster with the control plane node cp-1 and the worker worker-1, whose
// kube-apiserver lets only the user admin create objects.
func upgradeTestCluster() *fake.Clientset {
	client := fake.NewClientset(
		&corev1.Node{
			ObjectMeta: metav1.ObjectMeta{Name: "cp-1", Labels: map[string]string{constants.LabelNodeRoleControlPlane: ""}},
			Status:     corev1.NodeStatus{Addresses: []corev1.NodeAddress{{Type: corev1.NodeInternalIP, Address: "172.20.0.2"}}},
		},
		&corev1.Node{
			ObjectMeta: metav1.ObjectMeta{Name: "worker-1"},
			Status:     corev1.NodeStatus{Addresses: []corev1.NodeAddress{{Type: corev1.NodeInternalIP, Address: "172.20.0.3"}}},
		},
	)

	client.PrependReactor("create", "subjectaccessreviews", func(action k8stesting.Action) (bool, runtime.Object, error) {
		review := action.(k8stesting.CreateAction).GetObject().(*authorizationv1.SubjectAccessReview)
		review.Status.Allowed = review.Spec.ResourceAttributes.Verb != "create" || review.Spec.User == "admin"

		return true, review, nil
	})

	return client
}

// newUpgradeServer returns nodeapi on the control plane node cp-1 of upgradeTestCluster.
func newUpgradeServer(t *testing.T, upgrader *fakeUpgrader) (*Server, *fake.Clientset) {
	t.Helper()

	node := newNode(t, "cp-1", machine.TypeControlPlane)
	cluster := upgradeTestCluster()

	s := NewServer(node, zaptest.NewLogger(t))
	s.kubeClient = func(context.Context) (kubernetes.Interface, error) { return cluster, nil }
	s.upgradeKube = s.kubeClient
	s.newUpgrader = func(context.Context) (kubernetesUpgrader, error) { return upgrader, nil }

	return s, cluster
}

func kubernetesUpgradeBody(metadata, spec string) string {
	return `{"apiVersion":"node.heimdallos.dev/v1alpha1","kind":"KubernetesUpgrade","metadata":{` + metadata + `},"spec":{` + spec + `}}`
}

const kubernetesUpgradesPath = "/apis/" + GroupVersion + "/kubernetesupgrades"

func statusOfObject(t *testing.T, obj map[string]any) map[string]any {
	t.Helper()

	status, ok := obj["status"].(map[string]any)
	require.True(t, ok, "the object has no status: %v", obj)

	return status
}

func TestKubernetesUpgradeRefusesInvalidRequests(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		body string
		code int
		want string
	}{
		{
			name: "without a target version",
			body: kubernetesUpgradeBody(``, ``),
			code: http.StatusUnprocessableEntity,
			want: "spec.toVersion: Required value",
		},
		{
			name: "with a version that is not a full Kubernetes version",
			body: kubernetesUpgradeBody(``, `"toVersion":"1.38"`),
			code: http.StatusUnprocessableEntity,
			want: "spec.toVersion: Invalid value",
		},
		{
			name: "with an unknown inventory policy",
			body: kubernetesUpgradeBody(``, `"toVersion":"1.38.1","manifests":{"inventoryPolicy":"Adopt"}`),
			code: http.StatusUnprocessableEntity,
			want: "spec.manifests.inventoryPolicy: Unsupported value",
		},
		{
			name: "with a misspelled field",
			body: kubernetesUpgradeBody(``, `"toVersion":"1.38.1","prePullImage":false`),
			code: http.StatusBadRequest,
			want: "fields this API does not know",
		},
		{
			name: "with an image that carries a tag",
			body: kubernetesUpgradeBody(``, `"toVersion":"1.38.1","apiServerImage":"registry.k8s.io/kube-apiserver:v1.38.1"`),
			code: http.StatusUnprocessableEntity,
			want: "spec.apiServerImage: Invalid value",
		},
		{
			name: "with a negative reconcile timeout",
			body: kubernetesUpgradeBody(``, `"toVersion":"1.38.1","manifests":{"reconcileTimeout":"-1s"}`),
			code: http.StatusUnprocessableEntity,
			want: "spec.manifests.reconcileTimeout: Invalid value",
		},
		{
			name: "across two minor versions",
			body: kubernetesUpgradeBody(``, `"fromVersion":"1.36.2","toVersion":"1.38.1"`),
			code: http.StatusUnprocessableEntity,
			want: "an upgrade from 1.36.2 to 1.38.1 is not supported",
		},
		{
			name: "with a name too long for its ConfigMap",
			body: kubernetesUpgradeBody(`"name":"`+strings.Repeat("a", 240)+`"`, `"toVersion":"1.38.1"`),
			code: http.StatusUnprocessableEntity,
			want: "metadata.name: Invalid value",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			upgrader := &fakeUpgrader{lowest: "1.38.0"}
			s, _ := newUpgradeServer(t, upgrader)

			w := serve(t, s, nodeRequest(http.MethodPost, kubernetesUpgradesPath, "os:admin", tc.body))
			require.Equal(t, tc.code, w.Code, w.Body.String())
			assert.Contains(t, w.Body.String(), tc.want)
			assert.Empty(t, upgrader.calls())
		})
	}
}

func TestKubernetesUpgradeDryRunChecksWithoutChanges(t *testing.T) {
	t.Parallel()

	upgrader := &fakeUpgrader{
		lowest: "1.38.0",
		upgrade: func(_ context.Context, options k8sup.UpgradeOptions) error {
			options.Log("discovered controlplane nodes %q", []string{"172.20.0.2"})
			options.Log("updating manifests (dry run)")

			return nil
		},
	}
	s, cluster := newUpgradeServer(t, upgrader)

	w := serve(t, s, aggregatedRequest(http.MethodPost, kubernetesUpgradesPath+"?dryRun=All", "admin",
		kubernetesUpgradeBody(`"generateName":"k8s-"`, `"toVersion":"1.38.1"`)))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	obj := decode(t, w)
	status := statusOfObject(t, obj)

	assert.Equal(t, PhaseDryRun, status["phase"])
	assert.Equal(t, "1.38.0", status["fromVersion"])
	assert.Equal(t, "1.38.1", status["toVersion"])
	assert.Equal(t, []any{"cp-1"}, status["controlPlaneNodes"])
	assert.Equal(t, []any{"worker-1"}, status["workerNodes"])
	assert.Equal(t, "registry.k8s.io/kube-apiserver:v1.38.1", status["images"].(map[string]any)["apiServer"])
	assert.Equal(t, []any{`discovered controlplane nodes ["172.20.0.2"]`, "updating manifests (dry run)"}, status["log"])
	assert.Contains(t, status["message"], "passed the dry run; nothing was changed")
	assert.True(t, strings.HasPrefix(obj["metadata"].(map[string]any)["name"].(string), "k8s-"))

	calls := upgrader.calls()
	require.Len(t, calls, 1)
	assert.True(t, calls[0].DryRun)
	assert.False(t, calls[0].PrePullImages, "a dry run must not pull images onto the nodes")
	assert.Equal(t, "1.38.0", calls[0].Path.FromVersion())

	// a dry run takes no lock and leaves no record
	_, err := cluster.CoordinationV1().Leases(ServiceNamespace).Get(t.Context(), kubernetesUpgradeLease, metav1.GetOptions{})
	assert.Error(t, err)

	configMaps, err := cluster.CoreV1().ConfigMaps(ServiceNamespace).List(t.Context(), metav1.ListOptions{})
	require.NoError(t, err)
	assert.Empty(t, configMaps.Items)
}

func TestKubernetesUpgradeDryRunReportsAFailedCheck(t *testing.T) {
	t.Parallel()

	upgrader := &fakeUpgrader{
		lowest: "1.38.0",
		upgrade: func(context.Context, k8sup.UpgradeOptions) error {
			return errors.New("the cluster uses APIs removed in 1.38: flowcontrol.apiserver.k8s.io/v1beta3")
		},
	}
	s, _ := newUpgradeServer(t, upgrader)

	w := serve(t, s, nodeRequest(http.MethodPost, kubernetesUpgradesPath+"?dryRun=All", "os:admin", kubernetesUpgradeBody(``, `"toVersion":"1.38.1"`)))
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "the dry run of the upgrade from Kubernetes 1.38.0 to 1.38.1 failed: the cluster uses APIs removed")
}

func TestKubernetesUpgradeDryRunReturnsThePlanWhenTheChecksTakeTooLong(t *testing.T) { //nolint:paralleltest // changes dryRunTimeout
	saved := dryRunTimeout
	dryRunTimeout = 50 * time.Millisecond

	t.Cleanup(func() { dryRunTimeout = saved })

	upgrader := &fakeUpgrader{
		lowest: "1.38.0",
		upgrade: func(ctx context.Context, options k8sup.UpgradeOptions) error {
			options.Log("checking the nodes")
			<-ctx.Done()

			return ctx.Err()
		},
	}
	s, _ := newUpgradeServer(t, upgrader)

	w := serve(t, s, nodeRequest(http.MethodPost, kubernetesUpgradesPath+"?dryRun=All", "os:admin", kubernetesUpgradeBody(``, `"toVersion":"1.38.1"`)))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	status := statusOfObject(t, decode(t, w))
	assert.Equal(t, PhaseDryRun, status["phase"])
	assert.Contains(t, status["message"], "did not finish within 50ms")
	assert.Equal(t, []any{"checking the nodes"}, status["log"])
	assert.Equal(t, []any{"cp-1"}, status["controlPlaneNodes"])
}

// getKubernetesUpgrade reads an upgrade through the cluster API as the user reader.
func getKubernetesUpgrade(t *testing.T, s *Server, name string) map[string]any {
	t.Helper()

	w := serve(t, s, aggregatedRequest(http.MethodGet, kubernetesUpgradesPath+"/"+name, "reader", ""))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	return decode(t, w)
}

func waitForPhase(t *testing.T, s *Server, name, phase string) map[string]any {
	t.Helper()

	var status map[string]any

	require.Eventually(t, func() bool {
		status = statusOfObject(t, getKubernetesUpgrade(t, s, name))

		return status["phase"] == phase
	}, 10*time.Second, 20*time.Millisecond, "the upgrade did not reach the phase %s", phase)

	return status
}

func TestKubernetesUpgradeRunsInTheBackgroundOneAtATime(t *testing.T) {
	t.Parallel()

	proceed := make(chan struct{})

	upgrader := &fakeUpgrader{
		lowest: "1.38.0",
		upgrade: func(ctx context.Context, options k8sup.UpgradeOptions) error {
			options.Log("updating %q to version %q", "kube-apiserver", options.Path.ToVersion())

			select {
			case <-proceed:
			case <-ctx.Done():
				return ctx.Err()
			}

			options.Log("updating manifests")

			return nil
		},
	}
	s, cluster := newUpgradeServer(t, upgrader)

	w := serve(t, s, aggregatedRequest(http.MethodPost, kubernetesUpgradesPath, "admin",
		kubernetesUpgradeBody(`"name":"first"`, `"toVersion":"1.38.1","manifests":{"reconcileTimeout":"0s"}`)))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	created := decode(t, w)
	assert.Equal(t, PhaseAccepted, statusOfObject(t, created)["phase"])
	assert.Equal(t, "cp-1", created["metadata"].(map[string]any)["labels"].(map[string]any)[NodeLabel])

	waitForPhase(t, s, "first", PhaseRunning)

	// a second upgrade, a dry run too, is refused while the first one holds the lock
	for _, query := range []string{"", "?dryRun=All"} {
		w = serve(t, s, aggregatedRequest(http.MethodPost, kubernetesUpgradesPath+query, "admin",
			kubernetesUpgradeBody(`"name":"second"`, `"toVersion":"1.38.1"`)))
		require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
		assert.Contains(t, w.Body.String(), "Kubernetes upgrade first is running")
	}

	lease, err := cluster.CoordinationV1().Leases(ServiceNamespace).Get(t.Context(), kubernetesUpgradeLease, metav1.GetOptions{})
	require.NoError(t, err)
	assert.Equal(t, "first", *lease.Spec.HolderIdentity)

	close(proceed)

	status := waitForPhase(t, s, "first", PhaseSucceeded)
	assert.Equal(t, "Kubernetes was upgraded from 1.38.0 to 1.38.1", status["message"])
	assert.Equal(t, "updating manifests", status["currentStep"])
	assert.NotEmpty(t, status["startTime"])
	assert.NotEmpty(t, status["finishTime"])

	calls := upgrader.calls()
	require.Len(t, calls, 1)
	assert.False(t, calls[0].DryRun)
	assert.True(t, calls[0].PrePullImages)
	assert.True(t, calls[0].UpgradeKubelet)
	assert.True(t, calls[0].SkipManifestWait, "a reconcile timeout of zero skips the wait, as in talosctl")
	assert.Equal(t, ssa.InventoryPolicyAdoptIfNoInventory, calls[0].InventoryPolicy)
	assert.Equal(t, constants.KubeletImage, calls[0].KubeletImage)

	// the lock is released, so another upgrade may start
	require.Eventually(t, func() bool {
		lease, err = cluster.CoordinationV1().Leases(ServiceNamespace).Get(t.Context(), kubernetesUpgradeLease, metav1.GetOptions{})

		return err == nil && lease.Spec.HolderIdentity == nil
	}, 10*time.Second, 20*time.Millisecond)

	require.Eventually(t, func() bool {
		upgrader.mu.Lock()
		defer upgrader.mu.Unlock()

		return upgrader.closed == 1
	}, 10*time.Second, 20*time.Millisecond, "the clients of the upgrade were not closed")

	// the log subresource returns the lines of the run
	w = serve(t, s, aggregatedRequest(http.MethodGet, kubernetesUpgradesPath+"/first/log?tailLines=1", "reader", ""))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, "updating manifests\n", w.Body.String())

	w = serve(t, s, aggregatedRequest(http.MethodGet, kubernetesUpgradesPath+"/first/log", "reader", ""))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, "updating \"kube-apiserver\" to version \"1.38.1\"\nupdating manifests\n", w.Body.String())

	// kubectl get prints the table
	r := aggregatedRequest(http.MethodGet, kubernetesUpgradesPath, "reader", "")
	r.Header.Set("Accept", "application/json;as=Table;v=v1;g=meta.k8s.io,application/json")

	w = serve(t, s, r)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var table metav1.Table

	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &table))
	require.Len(t, table.Rows, 1)
	assert.Equal(t, []any{"first", "cp-1", PhaseSucceeded, "1.38.0", "1.38.1"}, table.Rows[0].Cells[:5])
}

func TestKubernetesUpgradeRecordsAFailure(t *testing.T) {
	t.Parallel()

	upgrader := &fakeUpgrader{
		lowest: "1.38.0",
		upgrade: func(_ context.Context, options k8sup.UpgradeOptions) error {
			options.Log(" > %q: pre-pulling %s", "172.20.0.2", "registry.k8s.io/kube-apiserver:v1.38.1")

			return errors.New(`error pre-pulling registry.k8s.io/kube-apiserver:v1.38.1 on 172.20.0.2: not found`)
		},
	}
	s, _ := newUpgradeServer(t, upgrader)

	w := serve(t, s, nodeRequest(http.MethodPost, kubernetesUpgradesPath, "os:admin",
		kubernetesUpgradeBody(`"name":"broken"`, `"toVersion":"1.38.1","upgradeKubelet":false`)))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	created := statusOfObject(t, decode(t, w))
	assert.Nil(t, created["workerNodes"], "workers are not touched without the kubelet upgrade")

	var status map[string]any

	require.Eventually(t, func() bool {
		w = serve(t, s, nodeRequest(http.MethodGet, kubernetesUpgradesPath+"/broken", "os:reader", ""))
		status = statusOfObject(t, decode(t, w))

		return status["phase"] == PhaseFailed
	}, 10*time.Second, 20*time.Millisecond)

	assert.Contains(t, status["message"], "the upgrade from Kubernetes 1.38.0 to 1.38.1 failed: error pre-pulling")
	assert.Equal(t, `> "172.20.0.2": pre-pulling registry.k8s.io/kube-apiserver:v1.38.1`, status["currentStep"])
}

func TestKubernetesUpgradeNeedsTheAdminRole(t *testing.T) {
	t.Parallel()

	upgrader := &fakeUpgrader{lowest: "1.38.0"}
	s, _ := newUpgradeServer(t, upgrader)
	body := kubernetesUpgradeBody(``, `"toVersion":"1.38.1"`)

	w := serve(t, s, aggregatedRequest(http.MethodPost, kubernetesUpgradesPath, "reader", body))
	require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Contains(t, decode(t, w)["message"], `user "reader" cannot create kubernetesupgrades`)

	w = serve(t, s, nodeRequest(http.MethodPost, kubernetesUpgradesPath, "os:operator", body))
	require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())

	assert.Empty(t, upgrader.calls())
}

func TestKubernetesUpgradeIsRefusedOnAWorker(t *testing.T) {
	t.Parallel()

	s := NewServer(newNode(t, "worker-1", machine.TypeWorker), zaptest.NewLogger(t))

	w := serve(t, s, nodeRequest(http.MethodGet, kubernetesUpgradesPath, "os:reader", ""))
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "node worker-1 is a worker; kubernetesupgrades are served by control plane nodes")
}

func TestKubernetesUpgradeInterruptedRunIsReportedAndTakenOver(t *testing.T) {
	t.Parallel()

	upgrader := &fakeUpgrader{lowest: "1.38.0"}
	s, cluster := newUpgradeServer(t, upgrader)
	ctx := t.Context()

	// the node that ran "stale" stopped: its record says Running and its lock expired
	stale := record{upgrade: KubernetesUpgrade{
		ObjectMeta: metav1.ObjectMeta{Name: "stale", Labels: map[string]string{NodeLabel: "cp-2"}},
		Spec:       KubernetesUpgradeSpec{ToVersion: "1.38.1"},
		Status:     KubernetesUpgradeStatus{Phase: PhaseRunning, FromVersion: "1.38.0", ToVersion: "1.38.1"},
	}}
	require.NoError(t, createRecord(ctx, cluster, findKind(handwrittenKinds(), resourceKubernetesUpgrades), &stale))

	lease := newLease("stale", time.Now().Add(-2*leaseDuration))
	_, err := cluster.CoordinationV1().Leases(ServiceNamespace).Create(ctx, lease, metav1.CreateOptions{})
	require.NoError(t, err)

	status := statusOfObject(t, getKubernetesUpgrade(t, s, "stale"))
	assert.Equal(t, PhaseFailed, status["phase"])
	assert.Contains(t, status["message"], "interrupted: nodeapi on control plane node cp-2 stopped")

	// a new upgrade takes the expired lock and records the old one as Failed for good
	w := serve(t, s, aggregatedRequest(http.MethodPost, kubernetesUpgradesPath, "admin", kubernetesUpgradeBody(`"name":"fresh"`, `"toVersion":"1.38.1"`)))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	cm, err := cluster.CoreV1().ConfigMaps(ServiceNamespace).Get(ctx, recordName("stale"), metav1.GetOptions{})
	require.NoError(t, err)

	saved, err := recordOf(cm)
	require.NoError(t, err)
	assert.Equal(t, PhaseFailed, saved.upgrade.Status.Phase)
	assert.NotNil(t, saved.upgrade.Status.FinishTime)

	waitForPhase(t, s, "fresh", PhaseSucceeded)
}

func TestKubernetesUpgradeRecordRoundTrip(t *testing.T) {
	t.Parallel()

	prePull := false
	// a decoded time is in the local zone
	started := metav1.NewTime(time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC).Local())

	original := record{
		upgrade: KubernetesUpgrade{
			TypeMeta:   metav1.TypeMeta{APIVersion: GroupVersion, Kind: "KubernetesUpgrade"},
			ObjectMeta: metav1.ObjectMeta{Name: "kubernetes-upgrade-abcde", Labels: map[string]string{NodeLabel: "cp-1"}},
			Spec: KubernetesUpgradeSpec{
				ToVersion:     "1.38.1",
				PrePullImages: &prePull,
				Manifests:     KubernetesUpgradeManifests{InventoryPolicy: "AdoptAll", ReconcileTimeout: &metav1.Duration{Duration: time.Minute}},
			},
			Status: KubernetesUpgradeStatus{
				Phase:       PhaseRunning,
				FromVersion: "1.38.0",
				ToVersion:   "1.38.1",
				CurrentStep: "updating manifests",
				StartTime:   &started,
			},
		},
		log: []string{"discovered controlplane nodes", "updating manifests"},
	}

	cm, err := original.configMap()
	require.NoError(t, err)
	assert.Equal(t, recordName("kubernetes-upgrade-abcde"), cm.Name)
	assert.Equal(t, "kubernetes-upgrade-abcde", cm.Labels[labelKubernetesUpgrade])
	assert.Equal(t, fieldManager, cm.Labels[labelManagedBy])

	decoded, err := recordOf(cm)
	require.NoError(t, err)
	assert.Equal(t, original.upgrade, decoded.upgrade)
	assert.Equal(t, original.log, decoded.log)
}

func TestKubernetesUpgradeLogKeepsTheNewestLines(t *testing.T) {
	t.Parallel()

	var log []string

	for i := range maxLogLines + 10 {
		log = appendLog(log, fmt.Sprintf("line %d", i))
	}

	require.Len(t, log, maxLogLines)
	assert.Equal(t, "line 10", log[0])
	assert.Equal(t, fmt.Sprintf("line %d", maxLogLines+9), log[len(log)-1])

	long := strings.Repeat("x", maxLogBytes/2)
	log = appendLog(nil, "first", long, long)
	assert.Equal(t, []string{long}, log, "the log stays below maxLogBytes")
}

func TestKubernetesUpgradeLease(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	cluster := fake.NewClientset()
	k := findKind(handwrittenKinds(), resourceKubernetesUpgrades)
	now := time.Now()

	interrupted, err := acquireLease(ctx, cluster, k, "one", now)
	require.NoError(t, err)
	assert.Empty(t, interrupted)

	_, err = acquireLease(ctx, cluster, k, "two", now)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Kubernetes upgrade one is running")

	require.NoError(t, renewLease(ctx, cluster, "one", now.Add(time.Minute)))
	assert.ErrorIs(t, renewLease(ctx, cluster, "two", now), errLeaseLost)

	// once the holder stops renewing, the lock expires and another upgrade takes it over
	interrupted, err = acquireLease(ctx, cluster, k, "two", now.Add(time.Minute+leaseDuration+time.Second))
	require.NoError(t, err)
	assert.Equal(t, "one", interrupted)
	assert.ErrorIs(t, renewLease(ctx, cluster, "one", now), errLeaseLost)

	// releasing by an upgrade which no longer holds the lock changes nothing
	require.NoError(t, releaseLease(ctx, cluster, "one"))

	state, err := readLease(ctx, cluster, now.Add(2*time.Minute+leaseDuration))
	require.NoError(t, err)
	assert.Equal(t, "two", state.holder)

	require.NoError(t, releaseLease(ctx, cluster, "two"))

	lease, err := cluster.CoordinationV1().Leases(ServiceNamespace).Get(ctx, kubernetesUpgradeLease, metav1.GetOptions{})
	require.NoError(t, err)
	assert.Nil(t, lease.Spec.HolderIdentity)
	assert.Equal(t, int32(leaseDuration/time.Second), *lease.Spec.LeaseDurationSeconds)
}

func TestKubernetesUpgradeRBAC(t *testing.T) {
	t.Parallel()

	rules := map[string][]any{}

	for _, obj := range registrationObjects([]byte("ca")) {
		if obj.GetKind() == "ClusterRole" {
			rules[obj.GetName()] = obj.Object["rules"].([]any)
		}
	}

	allows := func(role, resource, verb string) bool {
		for _, raw := range rules[role] {
			rule := raw.(map[string]any)

			resources, verbs := rule["resources"].([]any), rule["verbs"].([]any)

			if (containsAny(resources, resource) || containsAny(resources, "*")) && containsAny(verbs, verb) {
				return true
			}
		}

		return false
	}

	assert.True(t, allows(ClusterRoleAdmin, resourceKubernetesUpgrades, "create"))
	assert.True(t, allows(ClusterRoleAdmin, resourceKubernetesUpgrades, "get"))
	assert.True(t, allows(ClusterRoleReader, resourceKubernetesUpgrades, "get"))
	assert.True(t, allows(ClusterRoleReader, resourceKubernetesUpgrades, "list"))
	assert.False(t, allows(ClusterRoleReader, resourceKubernetesUpgrades, "create"))
	assert.False(t, allows(ClusterRoleOperator, resourceKubernetesUpgrades, "create"))

	k := findKind(handwrittenKinds(), resourceKubernetesUpgrades)
	assert.Equal(t, "os:admin", string(k.nodeRole(verbCreate)))
	assert.Equal(t, "os:reader", string(k.nodeRole(verbList)))
}

func containsAny(values []any, want string) bool {
	for _, v := range values {
		if v == want {
			return true
		}
	}

	return false
}
