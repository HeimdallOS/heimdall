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
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/siderolabs/go-kubernetes/kubernetes/ssa"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest"
	"go.uber.org/zap/zaptest/observer"
	authorizationv1 "k8s.io/api/authorization/v1"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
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

	mu        sync.Mutex
	options   []k8sup.UpgradeOptions
	endpoints []string
	closed    int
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

// blockingUpgrade is an upgrade that runs until its context ends.
func blockingUpgrade(ctx context.Context, options k8sup.UpgradeOptions) error {
	options.Log("updating %q to version %q", "kube-apiserver", options.Path.ToVersion())
	<-ctx.Done()

	return ctx.Err()
}

// upgradeTestCluster is a cluster with the control plane node cp-1 and the worker worker-1, whose
// kube-apiserver lets every user read and only the user admin change objects.
func upgradeTestCluster(extra ...runtime.Object) *fake.Clientset {
	objects := append([]runtime.Object{
		&corev1.Node{
			ObjectMeta: metav1.ObjectMeta{Name: "cp-1", Labels: map[string]string{constants.LabelNodeRoleControlPlane: ""}},
			Status:     corev1.NodeStatus{Addresses: []corev1.NodeAddress{{Type: corev1.NodeInternalIP, Address: "172.20.0.2"}}},
		},
		&corev1.Node{
			ObjectMeta: metav1.ObjectMeta{Name: "worker-1"},
			Status:     corev1.NodeStatus{Addresses: []corev1.NodeAddress{{Type: corev1.NodeInternalIP, Address: "172.20.0.3"}}},
		},
	}, extra...)

	client := fake.NewClientset(objects...)
	checkLeaseVersions(client)

	client.PrependReactor("create", "subjectaccessreviews", func(action k8stesting.Action) (bool, runtime.Object, error) {
		review := action.(k8stesting.CreateAction).GetObject().(*authorizationv1.SubjectAccessReview)
		verb := review.Spec.ResourceAttributes.Verb
		review.Status.Allowed = verb == "get" || verb == "list" || review.Spec.User == "admin"

		return true, review, nil
	})

	return client
}

// checkLeaseVersions makes the fake refuse an update of a Lease whose resource version is not the
// stored one, as kube-apiserver does; the fake tracker writes over the stored object. Without it
// a renewal could undo a cancel request written between its read and its write.
func checkLeaseVersions(client *fake.Clientset) {
	leases := coordinationv1.SchemeGroupVersion.WithResource("leases")

	var mu sync.Mutex

	// kube-apiserver gives a created object a resource version, which the fake tracker does not
	client.PrependReactor("create", "leases", func(action k8stesting.Action) (bool, runtime.Object, error) {
		mu.Lock()
		defer mu.Unlock()

		lease := action.(k8stesting.CreateAction).GetObject().(*coordinationv1.Lease).DeepCopy()
		lease.ResourceVersion = "1"

		return true, lease, client.Tracker().Create(leases, lease, lease.Namespace)
	})

	client.PrependReactor("update", "leases", func(action k8stesting.Action) (bool, runtime.Object, error) {
		mu.Lock()
		defer mu.Unlock()

		lease := action.(k8stesting.UpdateAction).GetObject().(*coordinationv1.Lease).DeepCopy()

		stored, err := client.Tracker().Get(leases, lease.Namespace, lease.Name)
		if err != nil {
			return true, nil, err
		}

		current := stored.(*coordinationv1.Lease).ResourceVersion
		if lease.ResourceVersion != "" && lease.ResourceVersion != current {
			return true, nil, apierrors.NewConflict(leases.GroupResource(), lease.Name, errors.New("the object has been modified; please apply your changes to the latest version and try again"))
		}

		version, _ := strconv.Atoi(current)
		lease.ResourceVersion = strconv.Itoa(version + 1)

		return true, lease, client.Tracker().Update(leases, lease, lease.Namespace)
	})
}

// upgradeTest is nodeapi on a control plane node of a test cluster, with the log it writes.
type upgradeTest struct {
	s       *Server
	cluster *fake.Clientset
	logs    *observer.ObservedLogs
}

// newUpgradeServer returns nodeapi on the control plane node cp-1 of upgradeTestCluster. Both
// ways to reach the cluster API lead to the same fake cluster.
func newUpgradeServer(t *testing.T, upgrader *fakeUpgrader) (*Server, *fake.Clientset) {
	t.Helper()

	ut := newUpgradeTest(t, "cp-1", upgradeTestCluster(), upgrader)

	return ut.s, ut.cluster
}

func newUpgradeTest(t *testing.T, nodeName string, cluster *fake.Clientset, upgrader *fakeUpgrader) *upgradeTest {
	t.Helper()

	core, logs := observer.New(zapcore.DebugLevel)
	logger := zap.New(zapcore.NewTee(zaptest.NewLogger(t).Core(), core))

	s := NewServer(newNode(t, nodeName, machine.TypeControlPlane), logger)
	s.kubeClient = func(context.Context) (kubernetes.Interface, error) { return cluster, nil }
	s.clusterKube = s.kubeClient
	s.newUpgrader = func(_ context.Context, endpoint string) (kubernetesUpgrader, error) {
		upgrader.mu.Lock()
		upgrader.endpoints = append(upgrader.endpoints, endpoint)
		upgrader.mu.Unlock()

		return upgrader, nil
	}

	// a run must end before the test does, as it logs to the test
	t.Cleanup(func() { s.stopKubernetesUpgrades(10 * time.Second) })

	return &upgradeTest{s: s, cluster: cluster, logs: logs}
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
			name: "with an endpoint that is not one",
			body: kubernetesUpgradeBody(``, `"toVersion":"1.38.1","endpoint":"https://10.5.0.2:6443/api"`),
			code: http.StatusUnprocessableEntity,
			want: "spec.endpoint: Invalid value",
		},
		{
			name: "with a timeout of zero",
			body: kubernetesUpgradeBody(``, `"toVersion":"1.38.1","timeout":"0s"`),
			code: http.StatusUnprocessableEntity,
			want: "spec.timeout: Invalid value",
		},
		{
			name: "with a timeout longer than six hours",
			body: kubernetesUpgradeBody(``, `"toVersion":"1.38.1","timeout":"7h"`),
			code: http.StatusUnprocessableEntity,
			want: "must be a duration longer than zero and at most 6h0m0s",
		},
		{
			name: "with a reconcile timeout as long as the timeout",
			body: kubernetesUpgradeBody(``, `"toVersion":"1.38.1","timeout":"10m","manifests":{"reconcileTimeout":"10m"}`),
			code: http.StatusUnprocessableEntity,
			want: "shorter than spec.timeout",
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

func TestKubernetesUpgradeDryRunThatDoesNotFinishIsIncomplete(t *testing.T) { //nolint:paralleltest // changes dryRunTimeout
	saved := dryRunTimeout
	dryRunTimeout = 50 * time.Millisecond

	t.Cleanup(func() { dryRunTimeout = saved })

	upgrader := &fakeUpgrader{
		lowest: "1.38.0",
		upgrade: func(ctx context.Context, options k8sup.UpgradeOptions) error {
			options.Log("discovered controlplane nodes %q", []string{"172.20.0.2"})
			options.Log("checking for removed Kubernetes component flags")
			<-ctx.Done()

			return ctx.Err()
		},
	}
	s, _ := newUpgradeServer(t, upgrader)

	w := serve(t, s, nodeRequest(http.MethodPost, kubernetesUpgradesPath+"?dryRun=All", "os:admin", kubernetesUpgradeBody(``, `"toVersion":"1.38.1"`)))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	status := statusOfObject(t, decode(t, w))
	assert.Equal(t, PhaseDryRunIncomplete, status["phase"], "a dry run that did not finish must not look like one that passed")
	assert.Contains(t, status["message"], "did not finish within 50ms, so these checks did not run: the check for removed API versions, "+
		"the kube-apiserver plan, the kube-controller-manager plan, the kube-scheduler plan, the kube-proxy plan, the kubelet plan, "+
		"the diff of the bootstrap manifests;")
	assert.Equal(t, []any{`discovered controlplane nodes ["172.20.0.2"]`, "checking for removed Kubernetes component flags"}, status["log"])
	assert.Equal(t, []any{"cp-1"}, status["controlPlaneNodes"])
}

func TestKubernetesUpgradeSkippedDryRunSteps(t *testing.T) {
	t.Parallel()

	assert.Equal(t, []string{"the diff of the bootstrap manifests"},
		skippedDryRunSteps([]string{"discovered controlplane nodes", `updating "kube-scheduler"`, "updating kube-proxy", "updating kubelet"}, true))
	assert.Equal(t, []string{"the diff of the bootstrap manifests"},
		skippedDryRunSteps([]string{"updating kube-proxy"}, false), "the kubelet plan is no check of an upgrade without the kubelets")
	assert.Len(t, skippedDryRunSteps(nil, true), len(dryRunSteps))
	assert.Empty(t, skippedDryRunSteps([]string{"updating manifests (dry run)"}, true))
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
	assert.Equal(t, "1h0m0s", created["spec"].(map[string]any)["timeout"], "the default timeout is written into the spec")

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
	assert.Equal(t, "Node", table.ColumnDefinitions[1].Name)
	assert.Equal(t, "The control plane node that runs the upgrade", table.ColumnDefinitions[1].Description)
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

	w = serve(t, s, aggregatedRequest(http.MethodDelete, kubernetesUpgradesPath+"/any", "reader", ""))
	require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Contains(t, decode(t, w)["message"], `user "reader" cannot delete kubernetesupgrades`)

	w = serve(t, s, nodeRequest(http.MethodDelete, kubernetesUpgradesPath+"/any", "os:operator", ""))
	require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Contains(t, decode(t, w)["message"], "delete of kubernetesupgrades needs the node API role os:admin")

	assert.Empty(t, upgrader.calls())
}

func TestKubernetesUpgradeIsRefusedOnAWorker(t *testing.T) {
	t.Parallel()

	s := NewServer(newNode(t, "worker-1", machine.TypeWorker), zaptest.NewLogger(t))

	w := serve(t, s, nodeRequest(http.MethodGet, kubernetesUpgradesPath, "os:reader", ""))
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "node worker-1 is a worker; kubernetesupgrades are served by control plane nodes")
}

// testClock is a clock a test moves forward.
type testClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.now
}

func (c *testClock) Add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.now = c.now.Add(d)
}

func TestKubernetesUpgradeInterruptedRunIsReportedAndTakenOver(t *testing.T) {
	t.Parallel()

	upgrader := &fakeUpgrader{lowest: "1.38.0"}
	s, cluster := newUpgradeServer(t, upgrader)
	clock := &testClock{now: time.Now()}
	s.now = clock.Now
	ctx := t.Context()

	// the node that ran "stale" stopped: its record says Running and nobody renews its lock;
	// the renew time it wrote comes from its own clock, which is far behind
	stale := record{upgrade: KubernetesUpgrade{
		ObjectMeta: metav1.ObjectMeta{Name: "stale", Labels: map[string]string{NodeLabel: "cp-2"}},
		Spec:       KubernetesUpgradeSpec{ToVersion: "1.38.1"},
		Status:     KubernetesUpgradeStatus{Phase: PhaseRunning, FromVersion: "1.38.0", ToVersion: "1.38.1"},
	}}
	require.NoError(t, createRecord(ctx, cluster, findKind(handwrittenKinds(), resourceKubernetesUpgrades), &stale))

	lease := newLease("stale", time.Now().Add(-time.Hour), defaultLeaseTiming)
	_, err := cluster.CoordinationV1().Leases(ServiceNamespace).Create(ctx, lease, metav1.CreateOptions{})
	require.NoError(t, err)

	// this node has just seen the lock, so it counts as held, whatever time the holder wrote
	assert.Equal(t, PhaseRunning, statusOfObject(t, getKubernetesUpgrade(t, s, "stale"))["phase"])

	w := serve(t, s, aggregatedRequest(http.MethodPost, kubernetesUpgradesPath, "admin", kubernetesUpgradeBody(`"name":"fresh"`, `"toVersion":"1.38.1"`)))
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())

	// it expires once this node saw it unchanged for its whole duration
	clock.Add(defaultLeaseTiming.duration + time.Second)

	status := statusOfObject(t, getKubernetesUpgrade(t, s, "stale"))
	assert.Equal(t, PhaseFailed, status["phase"])
	assert.Contains(t, status["message"], "interrupted: its run on control plane node cp-2 ended without writing its result")
	assert.Contains(t, status["message"], "the log of nodeservice cp-2.nodeapi")

	// a new upgrade takes the expired lock and records the old one as Failed for good
	w = serve(t, s, aggregatedRequest(http.MethodPost, kubernetesUpgradesPath, "admin", kubernetesUpgradeBody(`"name":"fresh"`, `"toVersion":"1.38.1"`)))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	cm, err := cluster.CoreV1().ConfigMaps(ServiceNamespace).Get(ctx, recordName("stale"), metav1.GetOptions{})
	require.NoError(t, err)

	saved, err := recordOf(cm)
	require.NoError(t, err)
	assert.Equal(t, PhaseFailed, saved.upgrade.Status.Phase)
	assert.NotNil(t, saved.upgrade.Status.FinishTime)

	waitForPhase(t, s, "fresh", PhaseSucceeded)
}

func TestKubernetesUpgradeReaderSeesTheResultOfARunThatEndsWhileItReads(t *testing.T) {
	t.Parallel()

	s, cluster := newUpgradeServer(t, &fakeUpgrader{lowest: "1.38.0"})
	ctx := t.Context()
	k := findKind(handwrittenKinds(), resourceKubernetesUpgrades)

	running := record{upgrade: KubernetesUpgrade{
		ObjectMeta: metav1.ObjectMeta{Name: "ending", Labels: map[string]string{NodeLabel: "cp-1"}},
		Spec:       KubernetesUpgradeSpec{ToVersion: "1.38.1"},
		Status:     KubernetesUpgradeStatus{Phase: PhaseRunning, FromVersion: "1.38.0", ToVersion: "1.38.1"},
	}}
	require.NoError(t, acquireLease(ctx, cluster, s.leases, k, "ending", time.Now(), defaultLeaseTiming, nil))
	require.NoError(t, createRecord(ctx, cluster, k, &running))

	// the run ends between the two reads of the reader, in the order a run ends: it writes its
	// result into the record, then releases the Lease
	ended := running
	ended.upgrade.Status.Phase = PhaseFailed
	ended.upgrade.Status.Message = "the upgrade failed: image not found"
	endedCM, err := ended.configMap()
	require.NoError(t, err)

	endedCM.ResourceVersion = ""

	var once sync.Once

	end := func() {
		once.Do(func() {
			// the tracker is written directly: the clientset is locked while a reactor runs
			require.NoError(t, cluster.Tracker().Update(corev1.SchemeGroupVersion.WithResource("configmaps"), endedCM, ServiceNamespace))

			obj, err := cluster.Tracker().Get(coordinationv1.SchemeGroupVersion.WithResource("leases"), ServiceNamespace, kubernetesUpgradeLease)
			require.NoError(t, err)

			lease := obj.(*coordinationv1.Lease).DeepCopy()
			lease.Spec.HolderIdentity = nil
			require.NoError(t, cluster.Tracker().Update(coordinationv1.SchemeGroupVersion.WithResource("leases"), lease, ServiceNamespace))
		})
	}

	// the run ends right after the reader read whichever of the two objects it reads first
	for _, gvr := range []schema.GroupVersionResource{
		corev1.SchemeGroupVersion.WithResource("configmaps"),
		coordinationv1.SchemeGroupVersion.WithResource("leases"),
	} {
		cluster.PrependReactor("get", gvr.Resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
			obj, err := cluster.Tracker().Get(gvr, action.GetNamespace(), action.(k8stesting.GetAction).GetName())
			end()

			return true, obj, err
		})
	}

	status := statusOfObject(t, getKubernetesUpgrade(t, s, "ending"))
	assert.Equal(t, PhaseFailed, status["phase"])
	assert.Equal(t, "the upgrade failed: image not found", status["message"], "the reader reports the result the run wrote, not an interruption")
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
	timing := defaultLeaseTiming
	now := time.Now()
	thisNode, otherNode := &leaseObserver{}, &leaseObserver{}

	// acquire takes the Lease and returns it as it was before, as the settler saw it
	acquire := func(observer *leaseObserver, name string, at time.Time) (leaseState, error) {
		var previous leaseState

		err := acquireLease(ctx, cluster, observer, k, name, at, timing, func(_ context.Context, _ kubernetes.Interface, state leaseState) error {
			previous = state

			return nil
		})

		return previous, err
	}

	previous, err := acquire(thisNode, "one", now)
	require.NoError(t, err)
	assert.Empty(t, previous.holder)

	_, err = acquire(thisNode, "two", now)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Kubernetes upgrade one is running")

	canceledBy, err := renewLease(ctx, cluster, "one", now.Add(time.Minute))
	require.NoError(t, err)
	assert.Empty(t, canceledBy)

	_, err = renewLease(ctx, cluster, "two", now)
	require.ErrorIs(t, err, errLeaseLost)
	assert.Contains(t, err.Error(), "Kubernetes upgrade one holds it now")

	// the other node first sees the renewed lock now, and takes it only after it stayed
	// unchanged for the whole duration by its own clock
	seen := now.Add(10 * time.Minute)

	_, err = acquire(otherNode, "two", seen)
	require.Error(t, err)

	_, err = acquire(otherNode, "two", seen.Add(timing.duration-time.Second))
	require.Error(t, err)

	previous, err = acquire(otherNode, "two", seen.Add(timing.duration+time.Second))
	require.NoError(t, err)
	assert.Equal(t, "one", previous.holder)

	_, err = renewLease(ctx, cluster, "one", now)
	require.ErrorIs(t, err, errLeaseLost)

	// releasing by an upgrade which no longer holds the lock changes nothing
	require.NoError(t, releaseLease(ctx, cluster, "one", nil))

	state, err := readLease(ctx, cluster, &leaseObserver{}, now)
	require.NoError(t, err)
	assert.Equal(t, "two", state.holder)
	assert.True(t, state.active)

	// a cancel request reaches the holder when it renews
	require.NoError(t, requestCancel(ctx, cluster, "two", "admin"))
	require.ErrorIs(t, requestCancel(ctx, cluster, "one", "admin"), errNotRunning)

	canceledBy, err = renewLease(ctx, cluster, "two", now)
	require.NoError(t, err)
	assert.Equal(t, "admin", canceledBy)

	// a result the run could not write stays on the Lease, and the cancel request goes
	require.NoError(t, releaseLease(ctx, cluster, "two", &leaseResult{phase: PhaseFailed, message: "canceled by admin"}))

	lease, err := cluster.CoordinationV1().Leases(ServiceNamespace).Get(ctx, kubernetesUpgradeLease, metav1.GetOptions{})
	require.NoError(t, err)
	assert.Nil(t, lease.Spec.HolderIdentity)
	assert.Equal(t, int32(timing.duration/time.Second), *lease.Spec.LeaseDurationSeconds)
	assert.Equal(t, map[string]string{
		annotationResultOf:      "two",
		annotationResultPhase:   PhaseFailed,
		annotationResultMessage: "canceled by admin",
	}, lease.Annotations)

	// the kept result stays on the Lease while it cannot be written into the record of its upgrade
	err = acquireLease(ctx, cluster, thisNode, k, "three", now, timing, func(context.Context, kubernetes.Interface, leaseState) error {
		return errors.New("ConfigMap not writable")
	})
	require.ErrorContains(t, err, "ConfigMap not writable")

	lease, err = cluster.CoordinationV1().Leases(ServiceNamespace).Get(ctx, kubernetesUpgradeLease, metav1.GetOptions{})
	require.NoError(t, err)
	assert.Nil(t, lease.Spec.HolderIdentity)
	assert.Equal(t, "two", lease.Annotations[annotationResultOf])

	// the next upgrade gets the kept result with the Lease and clears it
	previous, err = acquire(thisNode, "three", now)
	require.NoError(t, err)
	assert.Equal(t, "two", previous.lease.Annotations[annotationResultOf])

	lease, err = cluster.CoordinationV1().Leases(ServiceNamespace).Get(ctx, kubernetesUpgradeLease, metav1.GetOptions{})
	require.NoError(t, err)
	assert.Empty(t, lease.Annotations)

	// a deleted Lease is lost as well
	require.NoError(t, cluster.CoordinationV1().Leases(ServiceNamespace).Delete(ctx, kubernetesUpgradeLease, metav1.DeleteOptions{}))

	_, err = renewLease(ctx, cluster, "three", now)
	require.ErrorIs(t, err, errLeaseLost)
	assert.Contains(t, err.Error(), "was deleted")
}

func TestKubernetesUpgradeLeaseExpiryIgnoresTheClockOfTheHolder(t *testing.T) {
	t.Parallel()

	now := time.Now()
	timing := defaultLeaseTiming

	for _, tc := range []struct {
		name    string
		renewed time.Time
	}{
		{name: "the clock of the holder is behind", renewed: now.Add(-time.Hour)},
		{name: "the clock of the holder is ahead", renewed: now.Add(time.Hour)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			lease := newLease("one", tc.renewed, timing)
			observer := &leaseObserver{}

			assert.True(t, observer.active(lease, now), "a Lease seen for the first time is held")
			assert.True(t, observer.active(lease, now.Add(timing.duration-time.Second)))
			assert.False(t, observer.active(lease, now.Add(timing.duration+time.Second)), "a Lease unchanged for its duration expired")

			renewed := lease.DeepCopy()
			at := metav1.NewMicroTime(tc.renewed.Add(time.Second))
			renewed.Spec.RenewTime = &at

			assert.True(t, observer.active(renewed, now.Add(timing.duration+2*time.Second)), "a renewal makes the Lease held again")
		})
	}

	released := newLease("one", now, timing)
	released.Spec.HolderIdentity = nil
	assert.False(t, (&leaseObserver{}).active(released, now))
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
	assert.True(t, allows(ClusterRoleAdmin, resourceKubernetesUpgrades, "delete"))
	assert.False(t, allows(ClusterRoleAdmin, resourceUpgrades, "delete"), "delete is granted for kubernetesupgrades only")
	assert.False(t, allows(ClusterRoleOperator, resourceKubernetesUpgrades, "delete"))
	assert.False(t, allows(ClusterRoleReader, resourceKubernetesUpgrades, "delete"))
	assert.True(t, allows(ClusterRoleAdmin, resourceKubernetesUpgrades, "get"))
	assert.True(t, allows(ClusterRoleReader, resourceKubernetesUpgrades, "get"))
	assert.True(t, allows(ClusterRoleReader, resourceKubernetesUpgrades, "list"))
	assert.False(t, allows(ClusterRoleReader, resourceKubernetesUpgrades, "create"))
	assert.False(t, allows(ClusterRoleOperator, resourceKubernetesUpgrades, "create"))

	k := findKind(handwrittenKinds(), resourceKubernetesUpgrades)
	assert.Equal(t, "os:admin", string(k.nodeRole(verbCreate)))
	assert.Equal(t, "os:admin", string(k.nodeRole(verbDelete)))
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
