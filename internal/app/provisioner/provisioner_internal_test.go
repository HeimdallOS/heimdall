// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package provisioner

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest"
	"go.uber.org/zap/zaptest/observer"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	clientconfig "github.com/siderolabs/talos/pkg/machinery/client/config"
	"github.com/siderolabs/talos/pkg/machinery/config/configloader"
	"github.com/siderolabs/talos/pkg/machinery/config/generate/secrets"
	"github.com/siderolabs/talos/pkg/machinery/config/machine"
	"github.com/siderolabs/talos/pkg/machinery/resources/etcd"
	"github.com/siderolabs/talos/pkg/machinery/role"
)

const (
	testNamespace = "tenant-demo"
	testServiceIP = "10.96.12.34"
)

// fakeNodes are machines that change their etcd phase the way real ones do.
type fakeNodes struct {
	phases       map[string]etcd.MembershipPhase
	bootstrapped []string
	bootstrapErr error
	// slow machines accept a bootstrap request and go on waiting for a while.
	slow bool
	// serving are the addresses at which the Kubernetes API answers.
	serving map[string]bool
}

func (f *fakeNodes) Membership(_ context.Context, _ *secrets.Bundle, address string) (*etcd.MembershipStatusSpec, error) {
	phase, ok := f.phases[address]
	if !ok {
		return nil, errors.New("connection refused")
	}

	return &etcd.MembershipStatusSpec{Phase: phase}, nil
}

func (f *fakeNodes) Bootstrap(_ context.Context, _ *secrets.Bundle, address string) error {
	f.bootstrapped = append(f.bootstrapped, address)

	if f.bootstrapErr != nil {
		return f.bootstrapErr
	}

	if !f.slow {
		f.phases[address] = etcd.MembershipPhaseMember
	}

	return nil
}

func (f *fakeNodes) Kubeconfig(_ context.Context, bundle *secrets.Bundle, address, service string) ([]byte, error) {
	if !f.serving[service] {
		return nil, errWaiting
	}

	certificate, err := bundle.GenerateTalosAPIClientCertificate(role.MakeSet(role.Admin))
	if err != nil {
		return nil, err
	}

	return clientcmd.Write(clientcmdapi.Config{
		Clusters:       map[string]*clientcmdapi.Cluster{"c": {Server: kubernetesURL(address)}},
		AuthInfos:      map[string]*clientcmdapi.AuthInfo{"a": {ClientCertificateData: certificate.Crt, ClientKeyData: certificate.Key}},
		Contexts:       map[string]*clientcmdapi.Context{"x": {Cluster: "c", AuthInfo: "a"}},
		CurrentContext: "x",
	})
}

// stand is a provisioner with everything around it.
type stand struct {
	*Provisioner

	t     *testing.T
	nodes *fakeNodes
}

func newStand(t *testing.T, change func(*Options)) *stand {
	t.Helper()

	options := Options{
		Name: "demo", Namespace: testNamespace, ControlPlanes: 1,
		InstallerImage: "ghcr.io/heimdallos/installer:v0.0.0", PodSubnet: "10.42.0.0/16", ServiceSubnet: "10.43.0.0/16",
		Owner: metav1.OwnerReference{APIVersion: "apps/v1", Kind: "Deployment", Name: "demo-provisioner", UID: "owner"},
	}

	if change != nil {
		change(&options)
	}

	empty := func(name string) *corev1.Secret {
		return &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: testNamespace}}
	}

	kube := fake.NewClientset(
		&corev1.Service{
			ObjectMeta: metav1.ObjectMeta{Name: "demo", Namespace: testNamespace},
			Spec:       corev1.ServiceSpec{ClusterIP: testServiceIP},
		},
		empty("demo-machine-secrets"), empty("demo-node-api"), empty("demo-admin-kubeconfig"),
	)
	nodes := &fakeNodes{phases: map[string]etcd.MembershipPhase{}, serving: map[string]bool{testServiceIP: true}}

	p := New(options, kube, zaptest.NewLogger(t))
	p.nodes = nodes

	return &stand{Provisioner: p, t: t, nodes: nodes}
}

// ready is a stand whose machines have their configurations.
func ready(t *testing.T, change func(*Options)) *stand {
	t.Helper()

	s := newStand(t, change)
	require.ErrorIs(t, s.step(t.Context()), errWaiting)

	return s
}

// start runs a machine as a new pod in the given etcd phase, in place of the pod it had.
func (s *stand) start(name, instance, address string, phase etcd.MembershipPhase) {
	s.t.Helper()

	pods := s.kube.CoreV1().Pods(testNamespace)

	existing, err := pods.List(s.t.Context(), metav1.ListOptions{LabelSelector: MachineLabel + "=" + name})
	require.NoError(s.t, err)

	for _, pod := range existing.Items {
		delete(s.nodes.phases, pod.Status.PodIP)
		require.NoError(s.t, pods.Delete(s.t.Context(), pod.Name, metav1.DeleteOptions{}))
	}

	_, err = pods.Create(s.t.Context(), &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "virt-launcher-" + instance, Namespace: testNamespace, UID: types.UID(instance), Labels: map[string]string{MachineLabel: name, "app.kubernetes.io/instance": "demo"}},
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning, PodIP: address,
			ContainerStatuses: []corev1.ContainerStatus{{State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{StartedAt: metav1.Now()}}}},
		},
	}, metav1.CreateOptions{})
	require.NoError(s.t, err)

	s.nodes.phases[address] = phase
}

func (s *stand) secret(name string) *corev1.Secret {
	s.t.Helper()

	secret, err := s.kube.CoreV1().Secrets(testNamespace).Get(s.t.Context(), name, metav1.GetOptions{})
	require.NoError(s.t, err)

	return secret
}

func (s *stand) hasKubeconfig() bool {
	s.t.Helper()

	return len(s.secret("demo-admin-kubeconfig").Data) > 0
}

func TestConfigurationIsThereBeforeTheMachines(t *testing.T) {
	s := newStand(t, func(o *Options) { o.ControlPlanes, o.Workers = 3, 1 })

	require.ErrorIs(t, s.step(t.Context()), errWaiting)

	for name, wanted := range map[string]machine.Type{
		"demo-0": machine.TypeControlPlane, "demo-1": machine.TypeControlPlane, "demo-2": machine.TypeControlPlane,
		"demo-worker-0": machine.TypeWorker,
	} {
		secret := s.secret(name + "-config")
		assert.Equal(t, s.Owner, secret.OwnerReferences[0])

		loaded, err := configloader.NewFromBytes(secret.Data["userdata"])
		require.NoError(t, err)

		_, err = loaded.Validate(cloudMode{})
		require.NoError(t, err, name)

		assert.Equal(t, wanted, loaded.Machine().Type())
		assert.Equal(t, name, loaded.NetworkHostnameConfig().Hostname())
		assert.Equal(t, "https://"+testServiceIP+":6443", loaded.K8sClusterConfig().ClusterEndpoint().String())
		assert.Contains(t, loaded.Machine().Security().CertSANs(), "demo."+testNamespace+".svc")
		assert.Contains(t, loaded.Machine().Security().CertSANs(), "demo-node-api."+testNamespace+".svc")
		assert.Contains(t, string(secret.Data["userdata"]), "10.42.0.0/16")
	}
}

// cloudMode validates a configuration as a machine on a cloud platform does.
type cloudMode struct{}

func (cloudMode) String() string        { return "cloud" }
func (cloudMode) RequiresInstall() bool { return false }
func (cloudMode) InContainer() bool     { return false }

func TestWorkerConfigurationHoldsNoAuthorityKeys(t *testing.T) {
	s := newStand(t, func(o *Options) { o.Workers = 1 })
	require.ErrorIs(t, s.step(t.Context()), errWaiting)

	assert.NotContains(t, string(s.secret("demo-worker-0-config").Data["userdata"]), "PRIVATE KEY")
	assert.Contains(t, string(s.secret("demo-0-config").Data["userdata"]), "PRIVATE KEY")
}

func TestOneMachineBecomesACluster(t *testing.T) {
	s := newStand(t, nil)

	require.ErrorIs(t, s.step(t.Context()), errWaiting)
	assert.Empty(t, s.nodes.bootstrapped)

	s.start("demo-0", "first", "10.0.0.1", etcd.MembershipPhaseJoining)
	require.ErrorIs(t, s.step(t.Context()), errWaiting)
	assert.False(t, s.hasKubeconfig())

	require.NoError(t, s.step(t.Context()))
	require.NoError(t, s.step(t.Context()))
	assert.Equal(t, []string{"10.0.0.1"}, s.nodes.bootstrapped, "etcd is bootstrapped once")

	config, err := clientcmd.RESTConfigFromKubeConfig(s.secret("demo-admin-kubeconfig").Data["admin.svc"])
	require.NoError(t, err)
	assert.Equal(t, "https://demo."+testNamespace+".svc:6443", config.Host)

	talosconfig, err := clientconfig.FromBytes(s.secret("demo-node-api").Data["talosconfig"])
	require.NoError(t, err)
	assert.Equal(t, []string{"10.0.0.1"}, talosconfig.Contexts["demo"].Nodes)
	assert.Equal(t, []string{"demo-node-api." + testNamespace + ".svc"}, talosconfig.Contexts["demo"].Endpoints)
}

func TestFinishedClusterIsLeftAlone(t *testing.T) {
	s := ready(t, nil)
	s.start("demo-0", "first", "10.0.0.1", etcd.MembershipPhaseJoining)

	for range 3 {
		s.step(t.Context()) //nolint:errcheck // the last look below has to succeed
	}

	kube, ok := s.kube.(*fake.Clientset)
	require.True(t, ok)
	kube.ClearActions()
	require.NoError(t, s.step(t.Context()))

	for _, action := range kube.Actions() {
		assert.Contains(t, []string{"get", "list"}, action.GetVerb(), "%s of %s", action.GetVerb(), action.GetResource().Resource)
	}
}

// The machine answers some seconds before the Service passes connections on to it, and the kubeconfig
// names the Service.
func TestKubeconfigWaitsForTheService(t *testing.T) {
	s := ready(t, nil)
	s.start("demo-0", "first", "10.0.0.1", etcd.MembershipPhaseMember)
	s.nodes.serving = map[string]bool{"10.0.0.1": true}

	require.ErrorIs(t, s.step(t.Context()), errWaiting)
	assert.False(t, s.hasKubeconfig())

	s.nodes.serving[testServiceIP] = true

	require.NoError(t, s.step(t.Context()))
	assert.True(t, s.hasKubeconfig())
}

func TestReplacedMachineOfThreeIsNotBootstrapped(t *testing.T) {
	s := ready(t, func(o *Options) { o.ControlPlanes = 3 })
	s.start("demo-0", "a", "10.0.0.1", etcd.MembershipPhaseMember)
	s.start("demo-1", "b", "10.0.0.2", etcd.MembershipPhaseMember)
	s.start("demo-2", "c", "10.0.0.3", etcd.MembershipPhaseMember)
	require.NoError(t, s.step(t.Context()))

	s.start("demo-0", "d", "10.0.0.4", etcd.MembershipPhaseJoining)
	delete(s.nodes.phases, "10.0.0.2")
	delete(s.nodes.phases, "10.0.0.3")
	require.NoError(t, s.step(t.Context()))
	assert.Empty(t, s.nodes.bootstrapped)

	talosconfig, err := clientconfig.FromBytes(s.secret("demo-node-api").Data["talosconfig"])
	require.NoError(t, err)
	assert.Equal(t, []string{"10.0.0.4", "10.0.0.2", "10.0.0.3"}, talosconfig.Contexts["demo"].Nodes)
}

func TestClusterStartsEmptyWhenItsOnlyMachineLostTheDisk(t *testing.T) {
	s := ready(t, nil)
	s.start("demo-0", "a", "10.0.0.1", etcd.MembershipPhaseMember)
	require.NoError(t, s.step(t.Context()))

	secretsBefore := s.secret("demo-machine-secrets").Data[bundleKey]

	s.start("demo-0", "b", "10.0.0.2", etcd.MembershipPhaseJoining)
	require.NoError(t, s.step(t.Context()))
	assert.Equal(t, []string{"10.0.0.2"}, s.nodes.bootstrapped)
	assert.Equal(t, secretsBefore, s.secret("demo-machine-secrets").Data[bundleKey], "the kubeconfig people have stays valid")
}

func TestFailedBootstrapIsRepeatedOnTheSameMachine(t *testing.T) {
	s := ready(t, nil)
	s.start("demo-0", "a", "10.0.0.1", etcd.MembershipPhaseJoining)
	s.nodes.bootstrapErr = errors.New("time is not in sync yet")

	require.ErrorIs(t, s.step(t.Context()), s.nodes.bootstrapErr)

	s.nodes.bootstrapErr = nil

	require.ErrorIs(t, s.step(t.Context()), errWaiting)
	assert.Equal(t, []string{"10.0.0.1", "10.0.0.1"}, s.nodes.bootstrapped)
}

func TestAcceptedBootstrapIsNotRepeatedAtOnce(t *testing.T) {
	s := ready(t, nil)
	s.start("demo-0", "a", "10.0.0.1", etcd.MembershipPhaseJoining)
	s.nodes.slow = true

	for range 3 {
		require.ErrorIs(t, s.step(t.Context()), errWaiting)
	}

	assert.Len(t, s.nodes.bootstrapped, 1)

	delete(s.nodes.phases, "10.0.0.1")
	require.ErrorIs(t, s.step(t.Context()), errWaiting)

	s.nodes.phases["10.0.0.1"] = etcd.MembershipPhaseJoining

	require.ErrorIs(t, s.step(t.Context()), errWaiting)
	assert.Len(t, s.nodes.bootstrapped, 2, "a machine that restarted forgot the request")

	s.askedAt = time.Now().Add(-2 * bootstrapPatience)

	require.ErrorIs(t, s.step(t.Context()), errWaiting)
	assert.Len(t, s.nodes.bootstrapped, 3)
}

func TestMachinePodThatEndsHasNoAddress(t *testing.T) {
	s := newStand(t, nil)
	s.start("demo-0", "a", "10.0.0.1", etcd.MembershipPhaseMember)

	pods := s.kube.CoreV1().Pods(testNamespace)
	pod, err := pods.Get(t.Context(), "virt-launcher-a", metav1.GetOptions{})
	require.NoError(t, err)

	pod.DeletionTimestamp = new(metav1.Now())
	_, err = pods.Update(t.Context(), pod, metav1.UpdateOptions{})
	require.NoError(t, err)

	m, err := s.instance(t.Context(), "demo-0")
	require.NoError(t, err)
	assert.Equal(t, Machine{Name: "demo-0", Instance: "a"}, m)
}

func TestMachinesWaitForTheLoadBalancer(t *testing.T) {
	s := newStand(t, func(o *Options) { o.ExternalService = "demo-external" })
	services := s.kube.CoreV1().Services(testNamespace)

	external, err := services.Create(t.Context(), &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "demo-external", Namespace: testNamespace}}, metav1.CreateOptions{})
	require.NoError(t, err)

	require.ErrorIs(t, s.step(t.Context()), errWaiting)
	_, err = s.kube.CoreV1().Secrets(testNamespace).Get(t.Context(), "demo-0-config", metav1.GetOptions{})
	require.True(t, apierrors.IsNotFound(err), "a machine must not start without the address in its certificate")

	external.Status.LoadBalancer.Ingress = []corev1.LoadBalancerIngress{{IP: "192.0.2.7"}}
	_, err = services.Update(t.Context(), external, metav1.UpdateOptions{})
	require.NoError(t, err)

	require.ErrorIs(t, s.step(t.Context()), errWaiting)
	s.start("demo-0", "a", "10.0.0.1", etcd.MembershipPhaseMember)
	require.NoError(t, s.step(t.Context()))
	assert.Contains(t, string(s.secret("demo-0-config").Data["userdata"]), "192.0.2.7")

	config, err := clientcmd.RESTConfigFromKubeConfig(s.secret("demo-admin-kubeconfig").Data["admin.conf"])
	require.NoError(t, err)
	assert.Equal(t, "https://192.0.2.7:6443", config.Host)
}

func TestDamagedStateIsNotReplaced(t *testing.T) {
	s := newStand(t, nil)
	require.ErrorIs(t, s.step(t.Context()), errWaiting)

	secret := s.secret("demo-machine-secrets")
	secret.Data[bundleKey] = []byte("{}")
	_, err := s.kube.CoreV1().Secrets(testNamespace).Update(t.Context(), secret, metav1.UpdateOptions{})
	require.NoError(t, err)

	require.ErrorContains(t, s.step(t.Context()), "demo-machine-secrets")
	assert.Equal(t, "{}", string(s.secret("demo-machine-secrets").Data[bundleKey]))
}

func TestCertificatesAreRenewedBeforeTheyEnd(t *testing.T) {
	bundle, err := secrets.NewBundle(secrets.NewClock(), nil)
	require.NoError(t, err)

	certificate, err := bundle.GenerateTalosAPIClientCertificateWithTTL(role.MakeSet(role.Admin), 48*time.Hour)
	require.NoError(t, err)

	assert.False(t, certificateExpires(certificate.Crt, 24*time.Hour))
	assert.True(t, certificateExpires(certificate.Crt, 72*time.Hour))
	assert.True(t, certificateExpires(nil, 0))
}

// expiring replaces the client certificate in both published configurations by one that ends in two
// days, and returns the two old Secrets.
func (s *stand) expiring() (kubeconfig, talosconfig *corev1.Secret) {
	s.t.Helper()

	saved, err := s.loadState(s.t.Context())
	require.NoError(s.t, err)

	certificate, err := saved.bundle.GenerateTalosAPIClientCertificateWithTTL(role.MakeSet(role.Admin), 48*time.Hour)
	require.NoError(s.t, err)

	kubeconfig = s.secret("demo-admin-kubeconfig")

	for key, encoded := range kubeconfig.Data {
		config, err := clientcmd.Load(encoded)
		require.NoError(s.t, err)

		for _, user := range config.AuthInfos {
			user.ClientCertificateData, user.ClientKeyData = certificate.Crt, certificate.Key
		}

		kubeconfig.Data[key], err = clientcmd.Write(*config)
		require.NoError(s.t, err)
	}

	talosconfig = s.secret("demo-node-api")
	talosconfig.Data["talosconfig"], err = clientconfig.NewConfig("demo", []string{"old"}, saved.bundle.Certs.OS.Crt, certificate).Bytes()
	require.NoError(s.t, err)

	for _, secret := range []*corev1.Secret{kubeconfig, talosconfig} {
		_, err = s.kube.CoreV1().Secrets(testNamespace).Update(s.t.Context(), secret.DeepCopy(), metav1.UpdateOptions{})
		require.NoError(s.t, err)
	}

	return kubeconfig, talosconfig
}

func TestExpiringCredentialsAreReplaced(t *testing.T) {
	s := ready(t, nil)
	s.start("demo-0", "a", "10.0.0.1", etcd.MembershipPhaseMember)
	require.NoError(t, s.step(t.Context()))

	oldKubeconfig, oldTalosconfig := s.expiring()

	require.NoError(t, s.step(t.Context()))

	for key, encoded := range s.secret("demo-admin-kubeconfig").Data {
		assert.NotEqual(t, oldKubeconfig.Data[key], encoded, key)
		assert.False(t, kubeconfigExpires(encoded, 300*24*time.Hour), key)
	}

	encoded := s.secret("demo-node-api").Data["talosconfig"]
	assert.NotEqual(t, oldTalosconfig.Data["talosconfig"], encoded)

	talosconfig, err := clientconfig.FromBytes(encoded)
	require.NoError(t, err)
	assert.False(t, talosconfigExpires(talosconfig, 300*24*time.Hour))
	assert.Equal(t, []string{"demo-node-api." + testNamespace + ".svc"}, talosconfig.Contexts["demo"].Endpoints)
}

func TestLostStateOfARunningClusterIsNotReplaced(t *testing.T) {
	s := newStand(t, nil)
	s.start("demo-0", "a", "10.0.0.1", etcd.MembershipPhaseMember)

	require.ErrorContains(t, s.step(t.Context()), "restore the Secret from a backup")
	assert.Empty(t, s.secret("demo-machine-secrets").Data)
}

func TestPendingMachineDoesNotStopTheFirstStart(t *testing.T) {
	s := newStand(t, nil)

	_, err := s.kube.CoreV1().Pods(testNamespace).Create(t.Context(), &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "virt-launcher-a", Namespace: testNamespace, Labels: map[string]string{MachineLabel: "demo-0", "app.kubernetes.io/instance": "demo"}},
		Status:     corev1.PodStatus{Phase: corev1.PodPending},
	}, metav1.CreateOptions{})
	require.NoError(t, err)

	require.ErrorIs(t, s.step(t.Context()), errWaiting)
	assert.NotEmpty(t, s.secret("demo-machine-secrets").Data[bundleKey])
}

func TestStateIsWrittenOnlyOverWhatWasRead(t *testing.T) {
	s := newStand(t, nil)

	secret := s.secret("demo-machine-secrets")
	secret.ResourceVersion = "7"
	_, err := s.kube.CoreV1().Secrets(testNamespace).Update(t.Context(), secret, metav1.UpdateOptions{})
	require.NoError(t, err)

	kube, ok := s.kube.(*fake.Clientset)
	require.True(t, ok)

	// Somebody else has written version 8 meanwhile.
	kube.PrependReactor("update", "secrets", func(action clienttesting.Action) (bool, runtime.Object, error) {
		update, isUpdate := action.(clienttesting.UpdateAction)
		require.True(t, isUpdate)

		written, isSecret := update.GetObject().(*corev1.Secret)
		require.True(t, isSecret)
		assert.Equal(t, "7", written.ResourceVersion)

		return true, nil, apierrors.NewConflict(corev1.Resource("secrets"), written.Name, errors.New("changed"))
	})

	require.True(t, apierrors.IsConflict(s.step(t.Context())))
	_, err = s.kube.CoreV1().Secrets(testNamespace).Get(t.Context(), "demo-0-config", metav1.GetOptions{})
	assert.True(t, apierrors.IsNotFound(err), "no machine gets a configuration from secrets that were not saved")
}

func TestConfigurationsAreWrittenWithoutReadingThem(t *testing.T) {
	s := ready(t, nil)
	kube, ok := s.kube.(*fake.Clientset)
	require.True(t, ok)
	kube.ClearActions()

	// A provisioner that has just started does not know what the last one wrote.
	restarted := New(s.Options, kube, zaptest.NewLogger(t))
	restarted.nodes = s.nodes
	require.ErrorIs(t, restarted.step(t.Context()), errWaiting)

	for _, action := range kube.Actions() {
		if get, isGet := action.(clienttesting.GetAction); isGet && action.GetResource().Resource == "secrets" {
			assert.NotEqual(t, "demo-0-config", get.GetName())
		}
	}
}

func TestAddressThatComesLateIsPublishedAndReported(t *testing.T) {
	core, logs := observer.New(zap.WarnLevel)
	s := ready(t, nil)
	s.logger = zap.New(core)
	s.start("demo-0", "a", "10.0.0.1", etcd.MembershipPhaseMember)
	require.NoError(t, s.step(t.Context()))
	assert.Zero(t, logs.Len())

	pods := s.kube.CoreV1().Pods(testNamespace)
	pod, err := pods.Get(t.Context(), "virt-launcher-a", metav1.GetOptions{})
	require.NoError(t, err)

	pod.Status.ContainerStatuses[0].State.Running.StartedAt = metav1.NewTime(time.Now().Add(-time.Hour))
	_, err = pods.Update(t.Context(), pod, metav1.UpdateOptions{})
	require.NoError(t, err)

	s.Host = "demo.example"

	for range 2 {
		require.NoError(t, s.step(t.Context()))
	}

	require.Equal(t, 1, logs.Len(), "the warning is not repeated")
	assert.Contains(t, logs.All()[0].Message, "demo.example came too late for demo-0")

	config, err := clientcmd.RESTConfigFromKubeConfig(s.secret("demo-admin-kubeconfig").Data["admin.conf"])
	require.NoError(t, err)
	assert.Equal(t, "https://demo.example:6443", config.Host)
}

func TestLostQuorumIsReported(t *testing.T) {
	core, logs := observer.New(zap.WarnLevel)
	s := ready(t, func(o *Options) { o.ControlPlanes = 3 })
	s.logger = zap.New(core)
	s.start("demo-0", "a", "10.0.0.1", etcd.MembershipPhaseMember)
	s.start("demo-1", "b", "10.0.0.2", etcd.MembershipPhaseMember)
	s.start("demo-2", "c", "10.0.0.3", etcd.MembershipPhaseMember)
	require.NoError(t, s.step(t.Context()))

	s.start("demo-0", "d", "10.0.0.4", etcd.MembershipPhaseJoining)
	s.start("demo-1", "e", "10.0.0.5", etcd.MembershipPhaseJoining)
	require.NoError(t, s.step(t.Context()))

	require.Equal(t, 1, logs.Len())
	assert.Contains(t, logs.All()[0].Message, "2 of 3 control plane machines lost their data (demo-0, demo-1)")
	assert.Empty(t, s.nodes.bootstrapped)
}

func TestCheckSubnets(t *testing.T) {
	for _, test := range []struct{ pods, services, want string }{
		{"10.42.0.0/16", "10.43.0.0/16", ""},
		{"10.42.0.0/16", "10.42.128.0/17", "podSubnet 10.42.0.0/16 and serviceSubnet 10.42.128.0/17 overlap"},
		{"10.42.0.0/33", "10.43.0.0/16", `podSubnet "10.42.0.0/33"`},
		{"10.42.0.0/16", "10.300.0.0/16", `serviceSubnet "10.300.0.0/16"`},
		{"10.42.0.1/16", "10.43.0.0/16", "podSubnet 10.42.0.1/16 does not begin"},
	} {
		err := Options{PodSubnet: test.pods, ServiceSubnet: test.services}.CheckSubnets()
		if test.want == "" {
			require.NoError(t, err)

			continue
		}

		require.ErrorContains(t, err, test.want)
	}
}

func TestSubnetOfTheSurroundingClusterIsRefused(t *testing.T) {
	s := newStand(t, func(o *Options) { o.ServiceSubnet = "10.96.0.0/16" })

	require.ErrorContains(t, s.step(t.Context()), "serviceSubnet 10.96.0.0/16 contains "+testServiceIP)
}

func TestLastPart(t *testing.T) {
	err := errors.New(`rpc error: code = Unavailable desc = "transport: Error while dialing: dial tcp 10.0.0.1:50000: connect: connection refused"`)
	assert.Equal(t, "connection refused", lastPart(err))
	assert.Equal(t, "bootstrap is not available yet", lastPart(errors.New("rpc error: code = FailedPrecondition desc = bootstrap is not available yet")))
	assert.Equal(t, "plain", lastPart(errors.New("plain")))
}
