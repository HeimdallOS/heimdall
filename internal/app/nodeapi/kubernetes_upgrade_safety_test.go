// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package nodeapi

import (
	"context"
	"errors"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	k8stesting "k8s.io/client-go/testing"
	"k8s.io/client-go/util/retry"

	k8sup "github.com/siderolabs/talos/pkg/cluster/kubernetes"
	machineapi "github.com/siderolabs/talos/pkg/machinery/api/machine"
)

func TestKubernetesUpgradeCancelRequestWithoutAUserStopsTheRun(t *testing.T) {
	t.Parallel()

	ut := newUpgradeTest(t, "cp-1", upgradeTestCluster(), &fakeUpgrader{lowest: "1.38.0", upgrade: blockingUpgrade})
	ut.s.leaseTiming = fastLeaseTiming

	createUpgrade(t, ut.s, "nameless", `"toVersion":"1.38.1"`)
	waitForPhase(t, ut.s, "nameless", PhaseRunning)

	// anyone who may update Leases in kube-system can write the cancel request without a user;
	// a renewal may write the Lease in between, as on a real cluster
	leases := ut.cluster.CoordinationV1().Leases(ServiceNamespace)

	require.NoError(t, retry.RetryOnConflict(retry.DefaultRetry, func() error {
		lease, err := leases.Get(t.Context(), kubernetesUpgradeLease, metav1.GetOptions{})
		if err != nil {
			return err
		}

		lease.Annotations = map[string]string{annotationCancel: "nameless"}
		_, err = leases.Update(t.Context(), lease, metav1.UpdateOptions{})

		return err
	}))

	status := waitForPhase(t, ut.s, "nameless", PhaseFailed)
	assert.Contains(t, status["message"], "was canceled by "+unknownUser)
	waitForRelease(t, ut.cluster)
}

func TestKubernetesUpgradeRenewLeaseLeavesACanceledLeaseAlone(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	cluster := upgradeTestCluster()
	acquired := time.Now().Add(-time.Minute)

	lease := newLease("one", acquired, defaultLeaseTiming)
	lease.Annotations = map[string]string{annotationCancel: "one"}
	_, err := cluster.CoordinationV1().Leases(ServiceNamespace).Create(ctx, lease, metav1.CreateOptions{})
	require.NoError(t, err)

	canceledBy, err := renewLease(ctx, cluster, "one", time.Now())
	require.NoError(t, err)
	assert.Equal(t, unknownUser, canceledBy)

	// a canceled run does not renew, so the Lease expires if the run does not stop
	stored, err := cluster.CoordinationV1().Leases(ServiceNamespace).Get(ctx, kubernetesUpgradeLease, metav1.GetOptions{})
	require.NoError(t, err)
	assert.True(t, stored.Spec.RenewTime.Equal(lease.Spec.RenewTime), "a canceled Lease was renewed")
}

// endedRecord is the record of an upgrade that finished.
func endedRecord(name, phase string) record {
	return record{upgrade: KubernetesUpgrade{
		ObjectMeta: metav1.ObjectMeta{Name: name, Labels: map[string]string{NodeLabel: "cp-2"}},
		Spec:       KubernetesUpgradeSpec{ToVersion: "1.38.1"},
		Status:     KubernetesUpgradeStatus{Phase: phase, Message: "Kubernetes was upgraded from 1.38.0 to 1.38.1", FromVersion: "1.38.0", ToVersion: "1.38.1"},
	}}
}

func TestKubernetesUpgradeMarkInterruptedLeavesAFinishedRecord(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	cluster := upgradeTestCluster()
	k := findKind(handwrittenKinds(), resourceKubernetesUpgrades)
	expired := leaseState{holder: "done", lease: newLease("done", time.Now().Add(-time.Hour), defaultLeaseTiming)}

	finished := endedRecord("done", PhaseSucceeded)
	require.NoError(t, createRecord(ctx, cluster, k, &finished))

	before, err := cluster.CoreV1().ConfigMaps(ServiceNamespace).Get(ctx, recordName("done"), metav1.GetOptions{})
	require.NoError(t, err)

	require.NoError(t, markInterrupted(ctx, cluster, "done", expired, time.Now()))

	after, err := cluster.CoreV1().ConfigMaps(ServiceNamespace).Get(ctx, recordName("done"), metav1.GetOptions{})
	require.NoError(t, err)
	assert.Equal(t, before.Data, after.Data, "the record of a finished upgrade was written")
}

func TestKubernetesUpgradeMarkInterruptedYieldsToALateResult(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	cluster := upgradeTestCluster()
	k := findKind(handwrittenKinds(), resourceKubernetesUpgrades)
	expired := leaseState{holder: "late", lease: newLease("late", time.Now().Add(-time.Hour), defaultLeaseTiming)}

	running := endedRecord("late", PhaseRunning)
	require.NoError(t, createRecord(ctx, cluster, k, &running))

	// the run writes its result just before the interruption is written
	late := endedRecord("late", PhaseSucceeded)
	lateCM, err := late.configMap()
	require.NoError(t, err)

	var wrote atomic.Bool

	cluster.PrependReactor("update", "configmaps", func(k8stesting.Action) (bool, runtime.Object, error) {
		if wrote.Swap(true) {
			return false, nil, nil
		}

		// the tracker is written directly: the clientset is locked while a reactor runs
		require.NoError(t, cluster.Tracker().Update(corev1.SchemeGroupVersion.WithResource("configmaps"), lateCM, ServiceNamespace))

		return true, nil, apierrors.NewConflict(schema.GroupResource{Resource: "configmaps"}, recordName("late"), errors.New("the object has been modified"))
	})

	require.NoError(t, markInterrupted(ctx, cluster, "late", expired, time.Now()))
	assert.Equal(t, PhaseSucceeded, leaseRecordPhase(t, cluster, "late"), "the interruption overwrote the result the run wrote")
}

func TestKubernetesUpgradeRefusesWhileADeletedLockMayStillBeUsed(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	ut := newUpgradeTest(t, "cp-1", upgradeTestCluster(), &fakeUpgrader{lowest: "1.38.0"})
	clock := &testClock{now: time.Now()}
	ut.s.now = clock.Now
	k := findKind(handwrittenKinds(), resourceKubernetesUpgrades)

	// the run of "orphan" may still go on, but someone deleted its Lease
	orphan := endedRecord("orphan", PhaseRunning)
	require.NoError(t, createRecord(ctx, ut.cluster, k, &orphan))

	w := serve(t, ut.s, nodeRequest(http.MethodPost, kubernetesUpgradesPath, "os:admin", kubernetesUpgradeBody(`"name":"next"`, `"toVersion":"1.38.1"`)))
	require.Equal(t, http.StatusServiceUnavailable, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "the lock was deleted")
	assert.Contains(t, w.Body.String(), "wait 5m0s and send the request again")
	assert.Equal(t, "orphan", leaseHolder(t, ut.cluster), "the Lease was not created again for the upgrade in progress")

	// once the Lease stayed unchanged for its duration, the next upgrade takes it
	clock.Add(defaultLeaseTiming.duration + time.Second)

	createUpgrade(t, ut.s, "next", `"toVersion":"1.38.1"`)
	waitForPhase(t, ut.s, "next", PhaseSucceeded)
	assert.Equal(t, PhaseFailed, leaseRecordPhase(t, ut.cluster, "orphan"))
}

func TestKubernetesUpgradeNeedsANodeForEveryEtcdMember(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name       string
		members    []string
		listErr    error
		code       int
		want       string
		dryRunCode int
		dryRunWant string
	}{
		{
			name:    "an etcd member has no Node object",
			members: []string{"cp-1", "cp-3"},
			code:    http.StatusBadRequest,
			want:    "etcd member cp-3 has no control plane Node object",
		},
		{
			name:    "an etcd member reports the hostname of its Node",
			members: []string{"cp-1", "cp-1.example.com"},
			code:    http.StatusCreated,
		},
		{
			name:       "the etcd members cannot be listed",
			listErr:    errors.New("etcd is not running"),
			code:       http.StatusServiceUnavailable,
			want:       "listing the etcd members, to find every control plane node, failed: etcd is not running",
			dryRunCode: http.StatusCreated,
			dryRunWant: "warning: the real upgrade would be refused now, because listing the etcd members",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			cluster := upgradeTestCluster()
			node, err := cluster.CoreV1().Nodes().Get(t.Context(), "cp-1", metav1.GetOptions{})
			require.NoError(t, err)

			node.Status.Addresses = append(node.Status.Addresses, corev1.NodeAddress{Type: corev1.NodeHostName, Address: "cp-1.example.com"})
			_, err = cluster.CoreV1().Nodes().Update(t.Context(), node, metav1.UpdateOptions{})
			require.NoError(t, err)

			ut := newUpgradeTest(t, "cp-1", cluster, &fakeUpgrader{lowest: "1.38.0"})

			machine, ok := ut.s.local.machine.(*fakeMachine)
			require.True(t, ok)

			for _, member := range tc.members {
				machine.etcdMembers = append(machine.etcdMembers, &machineapi.EtcdMember{Hostname: member})
			}

			machine.etcdMembersErr = tc.listErr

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
		})
	}
}

func TestKubernetesUpgradeRefusesADowngrade(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		spec string
		code int
		want string
	}{
		{
			name: "a release candidate of the release the cluster runs",
			spec: `"toVersion":"1.38.0-rc.1"`,
			code: http.StatusUnprocessableEntity,
			want: "is lower than 1.38.0, the version the cluster runs; set spec.allowDowngrade: true to go back to it",
		},
		{
			name: "an earlier patch release",
			spec: `"fromVersion":"1.38.2","toVersion":"1.38.1"`,
			code: http.StatusUnprocessableEntity,
			want: "is lower than 1.38.2",
		},
		{
			name: "a downgrade that is allowed",
			spec: `"toVersion":"1.38.0-rc.1","allowDowngrade":true`,
			code: http.StatusCreated,
		},
		{
			name: "the version the cluster runs",
			spec: `"toVersion":"1.38.0"`,
			code: http.StatusCreated,
		},
		{
			name: "a version with build metadata",
			spec: `"toVersion":"1.38.1+heimdall"`,
			code: http.StatusUnprocessableEntity,
			want: "must not carry build metadata",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			s, _ := newUpgradeServer(t, &fakeUpgrader{lowest: "1.38.0"})

			w := serve(t, s, nodeRequest(http.MethodPost, kubernetesUpgradesPath+"?dryRun=All", "os:admin", kubernetesUpgradeBody(``, tc.spec)))
			require.Equal(t, tc.code, w.Code, w.Body.String())
			assert.Contains(t, w.Body.String(), tc.want)
		})
	}
}

func TestKubernetesUpgradeLogRange(t *testing.T) {
	t.Parallel()

	// the record keeps the last three of seven lines, numbered 4 to 6
	r := &record{log: []string{"four", "five", "six"}}
	r.upgrade.Status.LogLines = 7

	for _, tc := range []struct {
		name         string
		since, until int
		want         []string
	}{
		{name: "everything kept", since: -1, until: -1, want: []string{"four", "five", "six"}},
		{name: "after lines already read", since: 5, until: -1, want: []string{"five", "six"}},
		{name: "after lines no longer kept", since: 2, until: -1, want: []string{"four", "five", "six"}},
		{name: "up to the count read with the object", since: 4, until: 6, want: []string{"four", "five"}},
		{name: "nothing new", since: 7, until: -1, want: []string{}},
		{name: "a count beyond the log", since: 9, until: -1, want: []string{}},
		{name: "an end before the kept lines", since: -1, until: 3, want: []string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.ElementsMatch(t, tc.want, logRange(r, tc.since, tc.until))
		})
	}

	// a record written before lines were counted keeps all of them
	old := &record{log: []string{"one", "two"}}
	assert.Equal(t, []string{"two"}, logRange(old, 1, -1))
}

func TestKubernetesUpgradeLogAfterALineCount(t *testing.T) {
	t.Parallel()

	release := make(chan struct{})
	upgrader := &fakeUpgrader{
		lowest: "1.38.0",
		upgrade: func(ctx context.Context, options k8sup.UpgradeOptions) error {
			for _, line := range []string{"one", "two", "three"} {
				options.Log("%s", line)
			}

			select {
			case <-release:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		},
	}

	s, _ := newUpgradeServer(t, upgrader)

	createUpgrade(t, s, "counted", `"toVersion":"1.38.1"`)

	require.Eventually(t, func() bool {
		lines, _ := statusOfObject(t, getKubernetesUpgrade(t, s, "counted"))["logLines"].(float64)

		return lines == 3
	}, 10*time.Second, 10*time.Millisecond, "status.logLines does not count the three lines")

	w := serve(t, s, nodeRequest(http.MethodGet, kubernetesUpgradesPath+"/counted/log?sinceLine=1&untilLine=2", "os:reader", ""))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, "two\n", w.Body.String())

	w = serve(t, s, nodeRequest(http.MethodGet, kubernetesUpgradesPath+"/counted/log?sinceLine=-1", "os:reader", ""))
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "sinceLine must be a count of log lines")

	close(release)
	waitForPhase(t, s, "counted", PhaseSucceeded)
}

func TestKubernetesUpgradeStartedWhileNodeAPIStopsIsWaitedFor(t *testing.T) {
	t.Parallel()

	ut := newUpgradeTest(t, "cp-1", upgradeTestCluster(), &fakeUpgrader{lowest: "1.38.0", upgrade: blockingUpgrade})
	stopped := make(chan struct{})

	var once atomic.Bool

	// nodeapi starts to stop while the create takes the Lease
	ut.cluster.PrependReactor("create", "leases", func(k8stesting.Action) (bool, runtime.Object, error) {
		if once.Swap(true) {
			return false, nil, nil
		}

		go func() {
			ut.s.stopKubernetesUpgrades(10 * time.Second)
			close(stopped)
		}()

		// a stop that does not wait for this upgrade returns at once
		select {
		case <-stopped:
		case <-time.After(200 * time.Millisecond):
		}

		return false, nil, nil
	})

	var stoppedBeforeTheRun atomic.Bool

	ut.cluster.PrependReactor("create", "configmaps", func(k8stesting.Action) (bool, runtime.Object, error) {
		select {
		case <-stopped:
			stoppedBeforeTheRun.Store(true)
		default:
		}

		return false, nil, nil
	})

	createUpgrade(t, ut.s, "late", `"toVersion":"1.38.1"`)

	select {
	case <-stopped:
	case <-time.After(10 * time.Second):
		t.Fatal("nodeapi did not stop")
	}

	assert.False(t, stoppedBeforeTheRun.Load(), "nodeapi stopped before the upgrade it accepted had run")
	assert.Equal(t, PhaseFailed, leaseRecordPhase(t, ut.cluster, "late"))
	assert.Empty(t, leaseHolder(t, ut.cluster), "the lock was not released when nodeapi stopped")
}

func TestKubernetesUpgradeCancelRequestSurvivesARenewal(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	cluster := upgradeTestCluster()
	leases := coordinationv1.SchemeGroupVersion.WithResource("leases")

	_, err := cluster.CoordinationV1().Leases(ServiceNamespace).Create(ctx, newLease("busy", time.Now(), defaultLeaseTiming), metav1.CreateOptions{})
	require.NoError(t, err)

	var renewed atomic.Bool

	// the run renews the Lease between the read and the write of the cancel request
	cluster.PrependReactor("update", "leases", func(k8stesting.Action) (bool, runtime.Object, error) {
		if renewed.Swap(true) {
			return false, nil, nil
		}

		stored, err := cluster.Tracker().Get(leases, ServiceNamespace, kubernetesUpgradeLease)
		require.NoError(t, err)

		renewal := stored.(*coordinationv1.Lease).DeepCopy()
		renewal.ResourceVersion = "renewed"
		require.NoError(t, cluster.Tracker().Update(leases, renewal, ServiceNamespace))

		return false, nil, nil
	})

	require.NoError(t, requestCancel(ctx, cluster, "busy", "admin"))

	lease, err := cluster.CoordinationV1().Leases(ServiceNamespace).Get(ctx, kubernetesUpgradeLease, metav1.GetOptions{})
	require.NoError(t, err)
	assert.Equal(t, "busy", lease.Annotations[annotationCancel])
	assert.Equal(t, "admin", lease.Annotations[annotationCanceledBy])
}
