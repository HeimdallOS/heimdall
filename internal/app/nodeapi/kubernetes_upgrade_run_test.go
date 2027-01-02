// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package nodeapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/siderolabs/go-kubernetes/kubernetes/ssa"
	ssacli "github.com/siderolabs/go-kubernetes/kubernetes/ssa/cli"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	k8sup "github.com/siderolabs/talos/pkg/cluster/kubernetes"
	"github.com/siderolabs/talos/pkg/machinery/constants"
	"github.com/siderolabs/talos/pkg/machinery/textdiff"
)

// errConnectionRefused is what a client returns when the API server does not answer.
var errConnectionRefused = errors.New("dial tcp 127.0.0.1:6443: connect: connection refused")

// failWhile makes every action of verb on resource fail while fail is set.
func failWhile(client *fake.Clientset, verb, resource string, fail *atomic.Bool) {
	client.PrependReactor(verb, resource, func(k8stesting.Action) (bool, runtime.Object, error) {
		if fail.Load() {
			return true, nil, errConnectionRefused
		}

		return false, nil, nil
	})
}

func leaseHolder(t *testing.T, cluster kubernetes.Interface) string {
	t.Helper()

	lease, err := cluster.CoordinationV1().Leases(ServiceNamespace).Get(t.Context(), kubernetesUpgradeLease, metav1.GetOptions{})
	if err != nil || lease.Spec.HolderIdentity == nil {
		return ""
	}

	return *lease.Spec.HolderIdentity
}

func waitForRelease(t *testing.T, cluster kubernetes.Interface) {
	t.Helper()

	require.Eventually(t, func() bool { return leaseHolder(t, cluster) == "" }, 10*time.Second, 10*time.Millisecond, "the lock was not released")
}

func createUpgrade(t *testing.T, s *Server, name, spec string) {
	t.Helper()

	w := serve(t, s, nodeRequest(http.MethodPost, kubernetesUpgradesPath, "os:admin", kubernetesUpgradeBody(`"name":"`+name+`"`, spec)))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
}

// secretDiff is the diff pkg/cluster/kubernetes logs when the manifest sync creates a Secret.
const secretDiff = "--- a/v1.Secret/kube-system/bootstrap-token-abcdef\n" +
	"+++ b/v1.Secret/kube-system/bootstrap-token-abcdef\n" +
	"@@ -0,0 +1,8 @@\n" +
	"+apiVersion: v1\n" +
	"+data:\n" +
	"+  token-secret: c2VjcmV0LXRva2Vu\n" +
	"+kind: Secret\n" +
	"+stringData:\n" +
	"+  password: hunter2-plain\n"

var secretValues = []string{"c2VjcmV0LXRva2Vu", "hunter2-plain"}

// A Secret before and after the manifest sync changed it, as server-side apply diffs it.
const (
	secretBefore = "apiVersion: v1\ndata:\n  token-secret: b2xkLXRva2Vu\nkind: Secret\nmetadata:\n" +
		"  name: bootstrap-token-abcdef\n  namespace: kube-system\n"
	secretAfter = "apiVersion: v1\ndata:\n  token-secret: c2VjcmV0LXRva2Vu\nkind: Secret\nmetadata:\n" +
		"  name: bootstrap-token-abcdef\n  namespace: kube-system\nstringData:\n  password: hunter2-plain\n"
	secretSubject = "v1/Secret/kube-system/bootstrap-token-abcdef"
)

// logRealSecretDiffs logs the creation, the change and the deletion of a Secret with the code
// pkg/cluster/kubernetes uses: textdiff makes the diffs and ssacli logs the changes.
func logRealSecretDiffs(t *testing.T, options k8sup.UpgradeOptions) {
	t.Helper()

	diff := func(before, after string) string {
		path := "v1.Secret/kube-system/bootstrap-token-abcdef"

		text, err := textdiff.DiffWithCustomPaths(before, after, "a/"+path, "b/"+path)
		require.NoError(t, err)
		require.NotEmpty(t, text)

		return text
	}

	changes := []ssa.Change{
		{ChangeSetEntry: ssa.ChangeSetEntry{Subject: secretSubject, Action: ssa.CreatedAction}, Diff: diff("", secretAfter)},
		{ChangeSetEntry: ssa.ChangeSetEntry{Subject: secretSubject, Action: ssa.ConfiguredAction}, Diff: diff(secretBefore, secretAfter)},
		{ChangeSetEntry: ssa.ChangeSetEntry{Subject: secretSubject, Action: ssa.DeletedAction}, Diff: diff(secretAfter, "")},
	}

	ssacli.LogApplyResults(t.Context(), changes, nil, options.Log)
}

func TestKubernetesUpgradeRunKeepsNoRealDiffs(t *testing.T) {
	t.Parallel()

	ut := newUpgradeTest(t, "cp-1", upgradeTestCluster(), &fakeUpgrader{lowest: "1.38.0"})

	ku := KubernetesUpgrade{
		ObjectMeta: metav1.ObjectMeta{Name: "diffs", Labels: map[string]string{NodeLabel: "cp-1"}},
		Spec:       KubernetesUpgradeSpec{ToVersion: "1.38.1", Timeout: &metav1.Duration{Duration: time.Minute}},
	}

	run := ut.s.newKubernetesUpgradeRun(&ku, time.Now())
	defer run.cancel(nil)

	logRealSecretDiffs(t, k8sup.UpgradeOptions{LogOutput: run})

	log := strings.Join(run.record.log, "\n")
	assertNoSecret(t, "the log of the record", log)

	for _, marker := range []string{"--- a/", "+++ b/", "@@ ", "token-secret", "stringData"} {
		assert.NotContains(t, log, marker, "the log of the record holds a diff")
	}

	for _, action := range []string{"created", "configured", "deleted"} {
		assert.Contains(t, log, " < "+action+" "+secretSubject, "the line that names the change is kept")
	}

	assert.Equal(t, 3, strings.Count(log, diffOmitted), "each diff is replaced by one line")

	for _, entry := range ut.logs.All() {
		assertNoSecret(t, "the log of nodeapi", entry.Message)
		assert.NotContains(t, entry.Message, "+++ b/", "the log of nodeapi holds a diff")
	}
}

// logSecretDiffs logs a Secret as the server-side apply and the older manifest sync log it.
func logSecretDiffs(options k8sup.UpgradeOptions) {
	options.Log(" < %s %s", "Created", "v1/Secret/kube-system/bootstrap-token-abcdef")
	options.Log("%s", secretDiff)
	options.Log(" > processing manifest %s", "v1.Secret/kube-system/bootstrap-token-abcdef")
	options.Log("%s", secretDiff)
	options.Log(" < applied successfully")
	options.Log("%s", "@@ -1,20000 +1,20000 @@ diff too large to display\n")
}

func assertNoSecret(t *testing.T, where, text string) {
	t.Helper()

	for _, value := range secretValues {
		assert.NotContains(t, text, value, "%s holds the data of a Secret", where)
	}
}

func TestKubernetesUpgradeKeepsNoManifestDiffs(t *testing.T) {
	t.Parallel()

	upgrader := &fakeUpgrader{
		lowest: "1.38.0",
		upgrade: func(_ context.Context, options k8sup.UpgradeOptions) error {
			logSecretDiffs(options)

			return nil
		},
	}
	ut := newUpgradeTest(t, "cp-1", upgradeTestCluster(), upgrader)

	// the dry run returns its log in the status
	w := serve(t, ut.s, nodeRequest(http.MethodPost, kubernetesUpgradesPath+"?dryRun=All", "os:admin", kubernetesUpgradeBody(``, `"toVersion":"1.38.1"`)))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	assertNoSecret(t, "the dry run status", w.Body.String())
	omitted := strings.TrimSpace(diffOmitted)
	assert.Equal(t, []string{
		"< Created v1/Secret/kube-system/bootstrap-token-abcdef", omitted,
		"> processing manifest v1.Secret/kube-system/bootstrap-token-abcdef", omitted,
		"< applied successfully", omitted,
	}, trimmed(statusOfObject(t, decode(t, w))["log"].([]any)))

	createUpgrade(t, ut.s, "secret", `"toVersion":"1.38.1"`)
	waitForPhase(t, ut.s, "secret", PhaseSucceeded)
	waitForRelease(t, ut.cluster)

	cm, err := ut.cluster.CoreV1().ConfigMaps(ServiceNamespace).Get(t.Context(), recordName("secret"), metav1.GetOptions{})
	require.NoError(t, err)

	for key, value := range cm.Data {
		assertNoSecret(t, "ConfigMap key "+key, value)
	}

	assert.Contains(t, cm.Data[recordKeyLog], "< Created v1/Secret/kube-system/bootstrap-token-abcdef\n"+diffOmitted+"\n")

	w = serve(t, ut.s, aggregatedRequest(http.MethodGet, kubernetesUpgradesPath+"/secret/log", "reader", ""))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assertNoSecret(t, "the log subresource", w.Body.String())

	w = serve(t, ut.s, aggregatedRequest(http.MethodGet, kubernetesUpgradesPath+"/secret", "reader", ""))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assertNoSecret(t, "the object", w.Body.String())

	for _, entry := range ut.logs.All() {
		assertNoSecret(t, "the nodeapi log", fmt.Sprintf("%s %v", entry.Message, entry.ContextMap()))
	}
}

func trimmed(lines []any) []string {
	out := make([]string, len(lines))

	for i, line := range lines {
		out[i] = strings.TrimSpace(line.(string))
	}

	return out
}

func TestKubernetesUpgradeDryRunLogIsBounded(t *testing.T) {
	t.Parallel()

	log := newLineLog(3)

	for i := range 10 {
		fmt.Fprintf(log, "line %d", i) //nolint:errcheck
	}

	fmt.Fprintf(log, "line 10\nline 11") //nolint:errcheck

	assert.Equal(t, []string{"line 9", "line 10", "line 11"}, log.lines())
	assert.Equal(t, 3, cap(log.ring), "the dry run keeps no more lines than it returns")
}

// fastLeaseTiming lets a test see a run renew, fence and stop within seconds. A Lease counts its
// duration in whole seconds.
var fastLeaseTiming = leaseTiming{duration: 2 * time.Second, renewInterval: 20 * time.Millisecond, margin: time.Second}

// secondControlPlane is a control plane node besides cp-1, whose nodeapi serves
// kubernetesupgrades once newUpgradeTestWithPeers stubs it.
func secondControlPlane() *corev1.Node {
	return &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: "cp-2", Labels: map[string]string{constants.LabelNodeRoleControlPlane: ""}},
		Status:     corev1.NodeStatus{Addresses: []corev1.NodeAddress{{Type: corev1.NodeInternalIP, Address: "172.20.0.4"}}},
	}
}

// servesEverywhere answers for the other control plane nodes that they serve kubernetesupgrades.
func servesEverywhere(context.Context, target) (bool, error) { return true, nil }

func TestKubernetesUpgradeStopsWhenTheLockCannotBeRenewed(t *testing.T) {
	t.Parallel()

	var stoppedAfter atomic.Int64

	started := time.Now()
	upgrader := &fakeUpgrader{
		lowest: "1.38.0",
		upgrade: func(ctx context.Context, options k8sup.UpgradeOptions) error {
			err := blockingUpgrade(ctx, options)
			stoppedAfter.Store(int64(time.Since(started)))

			return err
		},
	}

	// another control plane node could take the lock once it expires
	cluster := upgradeTestCluster(secondControlPlane())

	var failLeases atomic.Bool

	failWhile(cluster, "update", "leases", &failLeases)

	ut := newUpgradeTest(t, "cp-1", cluster, upgrader)
	ut.s.leaseTiming = fastLeaseTiming
	ut.s.peerServesKubernetesUpgrades = servesEverywhere

	createUpgrade(t, ut.s, "fenced", `"toVersion":"1.38.1"`)
	waitForPhase(t, ut.s, "fenced", PhaseRunning)

	failLeases.Store(true)

	status := waitForPhase(t, ut.s, "fenced", PhaseFailed)
	assert.Contains(t, status["message"], "the lock could not be renewed for 1s, so the upgrade stopped before another control plane could take the lock")
	assert.Contains(t, status["message"], "connection refused")
	assert.Less(t, time.Duration(stoppedAfter.Load()), fastLeaseTiming.duration, "the run went on while its lock could expire")

	failLeases.Store(false)
	waitForRelease(t, cluster)
}

func TestKubernetesUpgradeOnTheOnlyControlPlaneOutlastsFailedRenewals(t *testing.T) {
	t.Parallel()

	finish := make(chan struct{})
	upgrader := &fakeUpgrader{
		lowest: "1.38.0",
		upgrade: func(ctx context.Context, _ k8sup.UpgradeOptions) error {
			select {
			case <-finish:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		},
	}

	cluster := upgradeTestCluster()

	var failLeases atomic.Bool

	failWhile(cluster, "update", "leases", &failLeases)

	ut := newUpgradeTest(t, "cp-1", cluster, upgrader)
	ut.s.leaseTiming = fastLeaseTiming

	createUpgrade(t, ut.s, "alone", `"toVersion":"1.38.1"`)
	waitForPhase(t, ut.s, "alone", PhaseRunning)

	// the renewals fail for longer than the fence of a cluster with several control planes, as
	// they do while the upgrade restarts the only kube-apiserver
	failLeases.Store(true)
	time.Sleep(fastLeaseTiming.duration - fastLeaseTiming.margin + 500*time.Millisecond)
	failLeases.Store(false)

	assert.Equal(t, PhaseRunning, leaseRecordPhase(t, cluster, "alone"), "the run on the only control plane stopped while kube-apiserver was away")

	close(finish)
	waitForPhase(t, ut.s, "alone", PhaseSucceeded)
}

// leaseRecordPhase reads the phase in the record of an upgrade, as its run wrote it.
func leaseRecordPhase(t *testing.T, cluster kubernetes.Interface, name string) string {
	t.Helper()

	cm, err := cluster.CoreV1().ConfigMaps(ServiceNamespace).Get(t.Context(), recordName(name), metav1.GetOptions{})
	require.NoError(t, err)

	r, err := recordOf(cm)
	require.NoError(t, err)

	return r.upgrade.Status.Phase
}

func TestKubernetesUpgradeStopsWhenTheLockIsLost(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		lose func(ctx context.Context, cluster kubernetes.Interface) error
		want string
	}{
		{
			name: "the Lease was deleted",
			lose: func(ctx context.Context, cluster kubernetes.Interface) error {
				return cluster.CoordinationV1().Leases(ServiceNamespace).Delete(ctx, kubernetesUpgradeLease, metav1.DeleteOptions{})
			},
			want: "the upgrade lost its lock: the Lease kube-system/heimdallos-kubernetes-upgrade was deleted",
		},
		{
			name: "another upgrade holds the Lease",
			lose: func(ctx context.Context, cluster kubernetes.Interface) error {
				leases := cluster.CoordinationV1().Leases(ServiceNamespace)

				lease, err := leases.Get(ctx, kubernetesUpgradeLease, metav1.GetOptions{})
				if err != nil {
					return err
				}

				other := "other"
				lease.Spec.HolderIdentity = &other

				_, err = leases.Update(ctx, lease, metav1.UpdateOptions{})

				return err
			},
			want: "the upgrade lost its lock: Kubernetes upgrade other holds it now",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			upgrader := &fakeUpgrader{lowest: "1.38.0", upgrade: blockingUpgrade}
			ut := newUpgradeTest(t, "cp-1", upgradeTestCluster(), upgrader)
			ut.s.leaseTiming = fastLeaseTiming

			createUpgrade(t, ut.s, "lost", `"toVersion":"1.38.1"`)
			waitForPhase(t, ut.s, "lost", PhaseRunning)

			require.NoError(t, tc.lose(t.Context(), ut.cluster))

			// the record is read directly: without the Lease, a reader reports the run as interrupted
			require.Eventually(t, func() bool {
				cm, err := ut.cluster.CoreV1().ConfigMaps(ServiceNamespace).Get(t.Context(), recordName("lost"), metav1.GetOptions{})
				require.NoError(t, err)

				r, err := recordOf(cm)
				require.NoError(t, err)

				return r.upgrade.Status.Phase == PhaseFailed && strings.Contains(r.upgrade.Status.Message, tc.want)
			}, 10*time.Second, 10*time.Millisecond, "the run did not stop with: %s", tc.want)

			// the run stops at the first renewal that finds the lock lost, not when the fence for
			// failed renewals ends it later
			cm, err := ut.cluster.CoreV1().ConfigMaps(ServiceNamespace).Get(t.Context(), recordName("lost"), metav1.GetOptions{})
			require.NoError(t, err)

			r, err := recordOf(cm)
			require.NoError(t, err)
			assert.NotContains(t, r.upgrade.Status.Message, "could not be renewed")
		})
	}
}

func TestKubernetesUpgradeDeleteCancelsARunOnThisNode(t *testing.T) {
	t.Parallel()

	upgrader := &fakeUpgrader{lowest: "1.38.0", upgrade: blockingUpgrade}
	ut := newUpgradeTest(t, "cp-1", upgradeTestCluster(), upgrader)

	createUpgrade(t, ut.s, "doomed", `"toVersion":"1.38.1"`)
	waitForPhase(t, ut.s, "doomed", PhaseRunning)

	w := serve(t, ut.s, aggregatedRequest(http.MethodDelete, kubernetesUpgradesPath+"/doomed", "admin", ""))
	require.Equal(t, http.StatusAccepted, w.Code, w.Body.String())

	answer := decode(t, w)
	assert.Equal(t, metav1.StatusSuccess, answer["status"])
	assert.Contains(t, answer["message"], "Kubernetes upgrade doomed is being canceled")
	assert.Empty(t, answer["details"].(map[string]any)["uid"], "kubectl delete must not wait for the object, which stays")

	status := waitForPhase(t, ut.s, "doomed", PhaseFailed)
	assert.Contains(t, status["message"], "the upgrade from Kubernetes 1.38.0 to 1.38.1 was canceled by admin")
	assert.Contains(t, status["message"], "create a new KubernetesUpgrade to continue")
	waitForRelease(t, ut.cluster)

	// deleting it again deletes the record
	w = serve(t, ut.s, aggregatedRequest(http.MethodDelete, kubernetesUpgradesPath+"/doomed", "admin", ""))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	w = serve(t, ut.s, aggregatedRequest(http.MethodGet, kubernetesUpgradesPath+"/doomed", "reader", ""))
	require.Equal(t, http.StatusNotFound, w.Code, w.Body.String())

	w = serve(t, ut.s, nodeRequest(http.MethodDelete, kubernetesUpgradesPath+"/doomed", "os:admin", ""))
	require.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
}

func TestKubernetesUpgradeDeleteCancelsARunOnAnotherNode(t *testing.T) {
	t.Parallel()

	cluster := upgradeTestCluster(&corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: "cp-2", Labels: map[string]string{constants.LabelNodeRoleControlPlane: ""}},
		Status:     corev1.NodeStatus{Addresses: []corev1.NodeAddress{{Type: corev1.NodeInternalIP, Address: "172.20.0.4"}}},
	})
	servesUpgrades := func(context.Context, target) (bool, error) { return true, nil }

	runner := newUpgradeTest(t, "cp-2", cluster, &fakeUpgrader{lowest: "1.38.0", upgrade: blockingUpgrade})
	runner.s.leaseTiming = fastLeaseTiming
	runner.s.peerServesKubernetesUpgrades = servesUpgrades

	receiver := newUpgradeTest(t, "cp-1", cluster, &fakeUpgrader{lowest: "1.38.0"})
	receiver.s.peerServesKubernetesUpgrades = servesUpgrades

	createUpgrade(t, runner.s, "remote", `"toVersion":"1.38.1"`)
	waitForPhase(t, receiver.s, "remote", PhaseRunning)

	w := serve(t, receiver.s, nodeRequest(http.MethodDelete, kubernetesUpgradesPath+"/remote", "os:admin", ""))
	require.Equal(t, http.StatusAccepted, w.Code, w.Body.String())
	assert.Contains(t, decode(t, w)["message"], "control plane node cp-2 stops it within")

	status := waitForPhase(t, receiver.s, "remote", PhaseFailed)
	assert.Contains(t, status["message"], "was canceled by node API client with roles os:admin")
	waitForRelease(t, cluster)

	lease, err := cluster.CoordinationV1().Leases(ServiceNamespace).Get(t.Context(), kubernetesUpgradeLease, metav1.GetOptions{})
	require.NoError(t, err)
	assert.NotContains(t, lease.Annotations, annotationCancel, "the cancel request is cleared with the lock")
}

func TestKubernetesUpgradeStopsWithNodeAPI(t *testing.T) {
	t.Parallel()

	upgrader := &fakeUpgrader{lowest: "1.38.0", upgrade: blockingUpgrade}
	ut := newUpgradeTest(t, "cp-1", upgradeTestCluster(), upgrader)

	createUpgrade(t, ut.s, "interrupted", `"toVersion":"1.38.1"`)
	waitForPhase(t, ut.s, "interrupted", PhaseRunning)

	started := time.Now()

	ut.s.stopKubernetesUpgrades(runStopTimeout)

	assert.Less(t, time.Since(started), runStopTimeout)

	// the result is written and the lock released before nodeapi returns
	cm, err := ut.cluster.CoreV1().ConfigMaps(ServiceNamespace).Get(t.Context(), recordName("interrupted"), metav1.GetOptions{})
	require.NoError(t, err)

	r, err := recordOf(cm)
	require.NoError(t, err)
	assert.Equal(t, PhaseFailed, r.upgrade.Status.Phase)
	assert.Contains(t, r.upgrade.Status.Message, "nodeapi stopped during the upgrade; create a new KubernetesUpgrade to continue")
	assert.Empty(t, leaseHolder(t, ut.cluster))

	// a stopping nodeapi starts no upgrade
	w := serve(t, ut.s, nodeRequest(http.MethodPost, kubernetesUpgradesPath, "os:admin", kubernetesUpgradeBody(``, `"toVersion":"1.38.1"`)))
	require.Equal(t, http.StatusServiceUnavailable, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "is stopping")
}

func TestKubernetesUpgradeKeepsTheResultOnTheLeaseWhenItCannotWriteIt(t *testing.T) { //nolint:paralleltest // changes finalWriteTimeout
	saved := finalWriteTimeout
	finalWriteTimeout = 300 * time.Millisecond

	t.Cleanup(func() { finalWriteTimeout = saved })

	cluster := upgradeTestCluster()

	var failRecords atomic.Bool

	failWhile(cluster, "update", "configmaps", &failRecords)

	upgrader := &fakeUpgrader{
		lowest: "1.38.0",
		upgrade: func(context.Context, k8sup.UpgradeOptions) error {
			failRecords.Store(true)

			return nil
		},
	}
	ut := newUpgradeTest(t, "cp-1", cluster, upgrader)

	createUpgrade(t, ut.s, "unwritten", `"toVersion":"1.38.1"`)
	waitForRelease(t, cluster)

	status := waitForPhase(t, ut.s, "unwritten", PhaseSucceeded)
	assert.Contains(t, status["message"], "Kubernetes was upgraded from 1.38.0 to 1.38.1 (the run on control plane node cp-1 could not write this result")
	assert.Contains(t, status["message"], "the log of nodeservice cp-1.nodeapi holds")

	// the next upgrade writes the kept result into the record
	failRecords.Store(false)

	createUpgrade(t, ut.s, "next", `"toVersion":"1.38.1"`)

	cm, err := cluster.CoreV1().ConfigMaps(ServiceNamespace).Get(t.Context(), recordName("unwritten"), metav1.GetOptions{})
	require.NoError(t, err)

	r, err := recordOf(cm)
	require.NoError(t, err)
	assert.Equal(t, PhaseSucceeded, r.upgrade.Status.Phase)

	waitForPhase(t, ut.s, "next", PhaseSucceeded)
	waitForRelease(t, cluster)
}

func TestKubernetesUpgradeReleasesTheLockWhenItsRecordCannotBeSaved(t *testing.T) {
	t.Parallel()

	cluster := upgradeTestCluster()
	ut := newUpgradeTest(t, "cp-1", cluster, &fakeUpgrader{lowest: "1.38.0"})

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	// the request ends while the record is saved, as when the client gives up
	cluster.PrependReactor("create", "configmaps", func(k8stesting.Action) (bool, runtime.Object, error) {
		cancel()

		return true, nil, errConnectionRefused
	})

	r := nodeRequest(http.MethodPost, kubernetesUpgradesPath, "os:admin", kubernetesUpgradeBody(`"name":"unsaved"`, `"toVersion":"1.38.1"`))
	w := serve(t, ut.s, r.WithContext(ctx))
	require.Equal(t, http.StatusServiceUnavailable, w.Code, w.Body.String())

	assert.Empty(t, leaseHolder(t, cluster), "the lock stays held until it expires")
}

func TestKubernetesUpgradeBookkeepingFallsBack(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		// down is the way to reach the cluster API that does not answer
		down string
	}{
		{name: "kube-apiserver on this node does not answer", down: "local"},
		{name: "the cluster endpoint does not answer", down: "endpoint"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			working := upgradeTestCluster()
			broken := fake.NewClientset()

			var down atomic.Bool

			down.Store(true)
			failWhile(broken, "*", "*", &down)

			ut := newUpgradeTest(t, "cp-1", working, &fakeUpgrader{lowest: "1.38.0"})

			local, endpoint := working, broken
			if tc.down == "local" {
				local, endpoint = broken, working
			}

			ut.s.kubeClient = func(context.Context) (kubernetes.Interface, error) { return local, nil }
			ut.s.clusterKube = func(context.Context) (kubernetes.Interface, error) { return endpoint, nil }

			createUpgrade(t, ut.s, "fallback", `"toVersion":"1.38.1"`)

			require.Eventually(t, func() bool {
				w := serve(t, ut.s, nodeRequest(http.MethodGet, kubernetesUpgradesPath+"/fallback", "os:reader", ""))

				return w.Code == http.StatusOK && statusOfObject(t, decode(t, w))["phase"] == PhaseSucceeded
			}, 10*time.Second, 10*time.Millisecond)

			waitForRelease(t, working)

			w := serve(t, ut.s, nodeRequest(http.MethodGet, kubernetesUpgradesPath, "os:reader", ""))
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())

			w = serve(t, ut.s, nodeRequest(http.MethodGet, kubernetesUpgradesPath+"/fallback/log", "os:reader", ""))
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())

			if tc.down == "endpoint" {
				assert.Empty(t, broken.Actions(), "kube-apiserver on this node answered, so the cluster endpoint was not asked")
			}
		})
	}
}

func TestKubernetesUpgradeUsesTheEndpointOfTheSpec(t *testing.T) {
	t.Parallel()

	upgrader := &fakeUpgrader{lowest: "1.38.0"}
	s, _ := newUpgradeServer(t, upgrader)

	createUpgrade(t, s, "endpoint", `"toVersion":"1.38.1","endpoint":"https://10.5.0.2:6443"`)
	waitForPhase(t, s, "endpoint", PhaseSucceeded)

	upgrader.mu.Lock()
	defer upgrader.mu.Unlock()

	assert.Equal(t, []string{"https://10.5.0.2:6443"}, upgrader.endpoints)
}

const testKubeconfig = `apiVersion: v1
kind: Config
clusters:
- name: test
  cluster:
    server: https://k8s.example.com:6443
contexts:
- name: test
  context: {cluster: test, user: admin}
current-context: test
users:
- name: admin
  user: {token: test}
`

func TestUpgradeClusterUsesTheEndpoint(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		endpoint string
		want     string
	}{
		{endpoint: "", want: "https://k8s.example.com:6443"},
		{endpoint: "10.5.0.2", want: "https://10.5.0.2:6443"},
		{endpoint: "https://lb.example.com:7443", want: "https://lb.example.com:7443"},
	} {
		c := &upgradeCluster{endpoint: tc.endpoint, kubeconfig: []byte(testKubeconfig)}

		config, err := c.K8sRestConfig(t.Context())
		require.NoError(t, err)
		assert.Equal(t, tc.want, config.Host, "endpoint %q", tc.endpoint)
	}
}

func TestKubernetesUpgradeListSkipsRecordsItCannotRead(t *testing.T) {
	t.Parallel()

	upgrader := &fakeUpgrader{lowest: "1.38.0"}
	ut := newUpgradeTest(t, "cp-1", upgradeTestCluster(), upgrader)
	ctx := t.Context()

	createUpgrade(t, ut.s, "good", `"toVersion":"1.38.1"`)
	waitForPhase(t, ut.s, "good", PhaseSucceeded)

	for _, cm := range []*corev1.ConfigMap{
		{
			ObjectMeta: metav1.ObjectMeta{Name: recordName("damaged"), Namespace: ServiceNamespace, Labels: map[string]string{
				labelKubernetesUpgrade: "damaged", labelManagedBy: fieldManager,
			}},
			Data: map[string]string{recordKeySpec: "{", recordKeyStatus: "{}"},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: recordName("foreign"), Namespace: ServiceNamespace, Labels: map[string]string{
				labelKubernetesUpgrade: "foreign",
			}},
			Data: map[string]string{recordKeySpec: "{}", recordKeyStatus: "{}"},
		},
	} {
		_, err := ut.cluster.CoreV1().ConfigMaps(ServiceNamespace).Create(ctx, cm, metav1.CreateOptions{})
		require.NoError(t, err)
	}

	w := serve(t, ut.s, nodeRequest(http.MethodGet, kubernetesUpgradesPath, "os:reader", ""))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	items := decode(t, w)["items"].([]any)
	require.Len(t, items, 1, "only the record nodeapi wrote and can read is listed")
	assert.Equal(t, "good", items[0].(map[string]any)["metadata"].(map[string]any)["name"])

	assert.NotEmpty(t, ut.logs.FilterMessageSnippet("leaving a damaged Kubernetes upgrade record out of the list").All())

	w = serve(t, ut.s, nodeRequest(http.MethodGet, kubernetesUpgradesPath+"/foreign", "os:reader", ""))
	require.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
}

func TestKubernetesUpgradeKeepsTheLastRecords(t *testing.T) {
	t.Parallel()

	upgrader := &fakeUpgrader{lowest: "1.38.0"}
	ut := newUpgradeTest(t, "cp-1", upgradeTestCluster(), upgrader)
	ctx := t.Context()
	k := findKind(handwrittenKinds(), resourceKubernetesUpgrades)
	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

	add := func(name, phase string, started time.Time) {
		at := metav1.NewTime(started)
		r := record{upgrade: KubernetesUpgrade{
			ObjectMeta: metav1.ObjectMeta{Name: name, Labels: map[string]string{NodeLabel: "cp-1"}},
			Spec:       KubernetesUpgradeSpec{ToVersion: "1.38.1"},
			Status:     KubernetesUpgradeStatus{Phase: phase, StartTime: &at},
		}}
		require.NoError(t, createRecord(ctx, ut.cluster, k, &r))
	}

	// the oldest record says it runs, so it is never deleted; the Lease, released by another
	// upgrade, no longer names it
	add("stale-running", PhaseRunning, base)

	released := newLease("old-20", base, defaultLeaseTiming)
	released.Spec.HolderIdentity = nil
	_, err := ut.cluster.CoordinationV1().Leases(ServiceNamespace).Create(ctx, released, metav1.CreateOptions{})
	require.NoError(t, err)

	for i := range maxRecords + 1 {
		add(fmt.Sprintf("old-%02d", i), PhaseSucceeded, base.Add(time.Duration(i+1)*time.Hour))
	}

	createUpgrade(t, ut.s, "newest", `"toVersion":"1.38.1"`)
	waitForPhase(t, ut.s, "newest", PhaseSucceeded)

	records, err := listRecords(ctx, ut.cluster, ut.s.logger)
	require.NoError(t, err)

	names := map[string]bool{}
	for _, r := range records {
		names[r.upgrade.Name] = true
	}

	assert.Len(t, records, maxRecords)
	assert.True(t, names["stale-running"], "a record that says it runs was deleted")
	assert.True(t, names["newest"])

	for _, deleted := range []string{"old-00", "old-01", "old-02"} {
		assert.False(t, names[deleted], "%s is among the oldest and should be deleted", deleted)
	}

	assert.True(t, names["old-03"])
}

func TestKubernetesUpgradeTimeout(t *testing.T) {
	t.Parallel()

	upgrader := &fakeUpgrader{lowest: "1.38.0", upgrade: blockingUpgrade}
	s, _ := newUpgradeServer(t, upgrader)

	createUpgrade(t, s, "slow", `"toVersion":"1.38.1","timeout":"200ms","manifests":{"reconcileTimeout":"0s"}`)

	status := waitForPhase(t, s, "slow", PhaseFailed)
	assert.Contains(t, status["message"], "the upgrade did not finish within 200ms; create a new KubernetesUpgrade to continue: "+
		"it detects the lowest version the cluster runs and goes on from there")
}

func TestKubernetesUpgradeWritesEvents(t *testing.T) {
	t.Parallel()

	upgrader := &fakeUpgrader{
		lowest: "1.38.0",
		upgrade: func(_ context.Context, options k8sup.UpgradeOptions) error {
			if options.UpgradeKubelet {
				return nil
			}

			return errors.New("kube-apiserver did not become ready")
		},
	}
	ut := newUpgradeTest(t, "cp-1", upgradeTestCluster(), upgrader)

	createUpgrade(t, ut.s, "good", `"toVersion":"1.38.1"`)
	waitForPhase(t, ut.s, "good", PhaseSucceeded)
	waitForRelease(t, ut.cluster)

	createUpgrade(t, ut.s, "bad", `"toVersion":"1.38.1","upgradeKubelet":false`)
	waitForPhase(t, ut.s, "bad", PhaseFailed)
	waitForRelease(t, ut.cluster)

	var events []corev1.Event

	require.Eventually(t, func() bool {
		list, err := ut.cluster.CoreV1().Events(ServiceNamespace).List(t.Context(), metav1.ListOptions{})
		require.NoError(t, err)

		events = list.Items

		return len(events) == 4
	}, 10*time.Second, 10*time.Millisecond)

	got := map[string]string{}

	for _, event := range events {
		got[event.InvolvedObject.Name+" "+event.Reason] = event.Type

		// kube-apiserver accepts an Event about a cluster-wide object in kube-system only with
		// an event time, an action and the reporting controller and instance
		assert.False(t, event.EventTime.IsZero())
		assert.NotEmpty(t, event.Action)
		assert.Empty(t, validation.IsQualifiedName(event.ReportingController))
		assert.Equal(t, "cp-1", event.ReportingInstance)
		assert.Empty(t, event.InvolvedObject.Namespace)
		assert.Equal(t, "KubernetesUpgrade", event.InvolvedObject.Kind)
		assert.LessOrEqual(t, len(event.Message), maxEventMessage)
	}

	assert.Equal(t, map[string]string{
		"good " + eventReasonRunning:   corev1.EventTypeNormal,
		"good " + eventReasonSucceeded: corev1.EventTypeNormal,
		"bad " + eventReasonRunning:    corev1.EventTypeNormal,
		"bad " + eventReasonFailed:     corev1.EventTypeWarning,
	}, got)
}

func TestKubernetesUpgradeNeedsEveryControlPlaneToServeIt(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name   string
		serves func(context.Context, target) (bool, error)
		code   int
		want   string
		// a dry run answers as a real create unless these are set
		dryRunCode int
		dryRunWant string
	}{
		{
			name:   "another control plane runs an older release",
			serves: func(context.Context, target) (bool, error) { return false, nil },
			code:   http.StatusBadRequest,
			want:   "control plane node cp-2 runs a release of HeimdallOS whose nodeapi does not serve kubernetesupgrades",
		},
		{
			name:       "another control plane does not answer",
			serves:     func(context.Context, target) (bool, error) { return false, errConnectionRefused },
			code:       http.StatusServiceUnavailable,
			want:       "checking that control plane node cp-2 serves kubernetesupgrades failed",
			dryRunCode: http.StatusCreated,
			dryRunWant: "nothing was changed; warning: the real upgrade would be refused now, because checking that control plane node cp-2 serves kubernetesupgrades failed",
		},
		{
			name:   "every control plane serves it",
			serves: func(context.Context, target) (bool, error) { return true, nil },
			code:   http.StatusCreated,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			cluster := upgradeTestCluster(secondControlPlane())

			var asked []target

			ut := newUpgradeTest(t, "cp-1", cluster, &fakeUpgrader{lowest: "1.38.0"})
			ut.s.peerServesKubernetesUpgrades = func(ctx context.Context, t target) (bool, error) {
				asked = append(asked, t)

				return tc.serves(ctx, t)
			}

			dryRunCode, dryRunWant := tc.code, tc.want
			if tc.dryRunCode != 0 {
				dryRunCode, dryRunWant = tc.dryRunCode, tc.dryRunWant
			}

			w := serve(t, ut.s, nodeRequest(http.MethodPost, kubernetesUpgradesPath+"?dryRun=All", "os:admin", kubernetesUpgradeBody(``, `"toVersion":"1.38.1"`)))
			require.Equal(t, dryRunCode, w.Code, w.Body.String())
			assert.Contains(t, w.Body.String(), dryRunWant)

			w = serve(t, ut.s, nodeRequest(http.MethodPost, kubernetesUpgradesPath, "os:admin", kubernetesUpgradeBody(``, `"toVersion":"1.38.1"`)))
			require.Equal(t, tc.code, w.Code, w.Body.String())
			assert.Contains(t, w.Body.String(), tc.want)

			assert.Equal(t, []target{{Name: "cp-2", Address: "172.20.0.4"}, {Name: "cp-2", Address: "172.20.0.4"}}, asked,
				"only the other control plane is asked, not this node or the worker")
		})
	}
}

func TestServesKubernetesUpgrades(t *testing.T) {
	t.Parallel()

	assert.True(t, servesKubernetesUpgrades(apiResourceList(handwrittenKinds())))
	assert.False(t, servesKubernetesUpgrades(&metav1.APIResourceList{APIResources: []metav1.APIResource{{Name: resourceUpgrades}}}),
		"an older release does not list kubernetesupgrades")
	assert.False(t, servesKubernetesUpgrades(&metav1.APIResourceList{APIResources: []metav1.APIResource{
		{Name: resourceKubernetesUpgrades, Verbs: []string{verbGet, verbList, verbCreate}},
	}}), "a release that cannot cancel an upgrade does not serve this kind")
}
