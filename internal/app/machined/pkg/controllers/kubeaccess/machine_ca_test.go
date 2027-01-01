// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package kubeaccess_test

import (
	"context"
	"encoding/pem"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/siderolabs/crypto/x509"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
	"go.uber.org/zap/zaptest"
	certificatesv1 "k8s.io/api/certificates/v1"
	certificatesv1beta1 "k8s.io/api/certificates/v1beta1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	clientgo "k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	"github.com/siderolabs/talos/internal/app/machined/pkg/controllers/ctest"
	kubeaccessctrl "github.com/siderolabs/talos/internal/app/machined/pkg/controllers/kubeaccess"
	"github.com/siderolabs/talos/pkg/machinery/config/container"
	"github.com/siderolabs/talos/pkg/machinery/config/types/k8s"
	"github.com/siderolabs/talos/pkg/machinery/constants"
	"github.com/siderolabs/talos/pkg/machinery/resources/config"
	"github.com/siderolabs/talos/pkg/machinery/resources/secrets"
)

const (
	oldCA = "-----BEGIN CERTIFICATE-----\nb2xk\n-----END CERTIFICATE-----\n"
	newCA = "-----BEGIN CERTIFICATE-----\nbmV3\n-----END CERTIFICATE-----\n"
)

type MachineCASuite struct {
	ctest.DefaultSuite

	client *fake.Clientset
}

func TestMachineCASuite(t *testing.T) {
	t.Parallel()

	s := &MachineCASuite{}

	s.DefaultSuite = ctest.DefaultSuite{
		Timeout: 15 * time.Second,
		AfterSetup: func(*ctest.DefaultSuite) {
			s.client = fake.NewClientset()

			// the fake client does not check that the namespace of an object exists
			s.client.PrependReactor("create", "configmaps", func(action clienttesting.Action) (bool, runtime.Object, error) {
				_, err := s.client.Tracker().Get(schema.GroupVersionResource{Version: "v1", Resource: "namespaces"}, "", action.GetNamespace())

				return err != nil, nil, err
			})

			s.Require().NoError(s.Runtime().RegisterController(&kubeaccessctrl.MachineCAController{
				NewKubernetesClient: func(kubeconfig string) (clientgo.Interface, func() error, error) {
					if kubeconfig != "admin" {
						return nil, nil, errors.New("unexpected kubeconfig")
					}

					return s.client, func() error { return nil }, nil
				},
			}))
		},
	}

	suite.Run(t, s)
}

func (s *MachineCASuite) createNamespaces(names ...string) {
	for _, name := range names {
		_, err := s.client.CoreV1().Namespaces().Create(s.Ctx(), &corev1.Namespace{Name: name}, metav1.CreateOptions{})
		s.Require().NoError(err)
	}
}

func (s *MachineCASuite) createSecrets(cas ...string) *secrets.OSRoot {
	kubernetesSecrets := secrets.NewKubernetes()
	kubernetesSecrets.TypedSpec().LocalhostAdminKubeconfig = "admin"
	s.Create(kubernetesSecrets)

	osRoot := secrets.NewOSRoot(secrets.OSRootID)
	osRoot.TypedSpec().IssuingCA = &x509.PEMEncodedCertificateAndKey{Crt: []byte(cas[0]), Key: []byte("private key")}
	setCAs(osRoot, cas...)
	s.Create(osRoot)

	return osRoot
}

func setCAs(osRoot *secrets.OSRoot, cas ...string) {
	osRoot.TypedSpec().AcceptedCAs = nil

	for _, ca := range cas {
		osRoot.TypedSpec().AcceptedCAs = append(osRoot.TypedSpec().AcceptedCAs, &x509.PEMEncodedCertificate{Crt: []byte(ca)})
	}
}

func machineConfig(s *MachineCASuite, namespaces ...string) *config.MachineConfig {
	doc := k8s.NewKubeMachineCAConfigV1Alpha1()
	doc.MachineCAConfigMap.ConfigMapNamespaces = namespaces

	provider, err := container.New(doc)
	s.Require().NoError(err)

	return config.NewMachineConfig(provider)
}

func (s *MachineCASuite) updateConfig(cfg *config.MachineConfig) {
	current, err := s.State().Get(s.Ctx(), cfg.Metadata())
	s.Require().NoError(err)

	cfg.Metadata().SetVersion(current.Metadata().Version())
	s.Update(cfg)
}

func (s *MachineCASuite) configMap(namespace string) (*corev1.ConfigMap, error) {
	return s.client.CoreV1().ConfigMaps(namespace).Get(s.Ctx(), constants.KubernetesMachineCAConfigMapName, metav1.GetOptions{})
}

func (s *MachineCASuite) assertPublished(namespace, bundle string) {
	s.EventuallyWithT(func(collect *assert.CollectT) {
		configMap, err := s.configMap(namespace)
		require.NoError(collect, err)

		assert.Equal(collect, map[string]string{"ca.crt": bundle}, configMap.Data)
	}, 5*time.Second, 10*time.Millisecond)
}

func (s *MachineCASuite) assertDeleted(namespace string) {
	s.EventuallyWithT(func(collect *assert.CollectT) {
		_, err := s.configMap(namespace)
		assert.True(collect, apierrors.IsNotFound(err), "%v", err)
	}, 5*time.Second, 10*time.Millisecond)
}

func (s *MachineCASuite) TestRotation() {
	s.createNamespaces("monitoring")
	s.Create(machineConfig(s, "monitoring"))

	osRoot := s.createSecrets(oldCA)
	s.assertPublished("monitoring", oldCA)

	// the order of the CAs changes when the nodes switch to the new one
	for _, cas := range [][]string{{newCA, oldCA}, {oldCA, newCA}, {oldCA, newCA, newCA}} {
		setCAs(osRoot, cas...)
		s.Update(osRoot)
		s.assertPublished("monitoring", oldCA+newCA)
	}

	setCAs(osRoot, newCA)
	s.Update(osRoot)
	s.assertPublished("monitoring", newCA)
}

func (s *MachineCASuite) TestNamespaces() {
	s.createNamespaces("monitoring", "observability")
	s.createSecrets(oldCA)

	s.Create(machineConfig(s, "monitoring", "observability", "missing"))
	s.assertPublished("monitoring", oldCA)
	s.assertPublished("observability", oldCA)

	s.updateConfig(machineConfig(s, "observability"))
	s.assertDeleted("monitoring")
	s.assertPublished("observability", oldCA)

	s.Destroy(machineConfig(s, "observability"))
	s.assertDeleted("observability")
}

// createConfigMap creates the ConfigMap as somebody else would.
func (s *MachineCASuite) createConfigMap(namespace string, change func(*corev1.ConfigMap)) {
	configMap := &corev1.ConfigMap{
		Name: constants.KubernetesMachineCAConfigMapName,
		UID:  types.UID(namespace),
		Data: map[string]string{"ca.crt": "mine"},
	}
	change(configMap)

	_, err := s.client.CoreV1().ConfigMaps(namespace).Create(s.Ctx(), configMap, metav1.CreateOptions{})
	s.Require().NoError(err)
}

func trustBundleConfig(s *MachineCASuite) *config.MachineConfig {
	doc := k8s.NewKubeMachineCAConfigV1Alpha1()
	doc.MachineCAClusterTrustBundle = new(true)

	provider, err := container.New(doc)
	s.Require().NoError(err)

	return config.NewMachineConfig(provider)
}

// serveTrustBundles makes the fake API server answer as one which serves the resources of the versions.
func (s *MachineCASuite) serveTrustBundles(versions ...string) {
	s.client.Resources = []*metav1.APIResourceList{
		{GroupVersion: "certificates.k8s.io/v1", APIResources: []metav1.APIResource{{Name: "certificatesigningrequests"}}},
	}

	for _, version := range versions {
		s.client.Resources = append(s.client.Resources, &metav1.APIResourceList{
			GroupVersion: "certificates.k8s.io/" + version,
			APIResources: []metav1.APIResource{{Name: "clustertrustbundles"}},
		})
	}
}

func (s *MachineCASuite) TestTrustBundleBeta() {
	s.serveTrustBundles("v1beta1")

	get := func() (string, error) {
		bundle, err := s.client.CertificatesV1beta1().ClusterTrustBundles().Get(s.Ctx(), constants.KubernetesMachineCATrustBundleName, metav1.GetOptions{})
		if err != nil {
			return "", err
		}

		return bundle.Spec.TrustBundle, nil
	}

	s.testTrustBundle(get)
}

func (s *MachineCASuite) TestTrustBundleStable() {
	s.client.Resources = []*metav1.APIResourceList{
		{GroupVersion: "certificates.k8s.io/v1", APIResources: []metav1.APIResource{{Name: "certificatesigningrequests"}, {Name: "clustertrustbundles"}}},
		{GroupVersion: "certificates.k8s.io/v1beta1", APIResources: []metav1.APIResource{{Name: "clustertrustbundles"}}},
	}

	get := func() (string, error) {
		bundle, err := s.client.CertificatesV1().ClusterTrustBundles().Get(s.Ctx(), constants.KubernetesMachineCATrustBundleName, metav1.GetOptions{})
		if err != nil {
			return "", err
		}

		return bundle.Spec.TrustBundle, nil
	}

	s.testTrustBundle(get)
}

func (s *MachineCASuite) testTrustBundle(get func() (string, error)) {
	assertPublished := func(expected string) {
		s.EventuallyWithT(func(collect *assert.CollectT) {
			bundle, err := get()
			require.NoError(collect, err)

			assert.Equal(collect, expected, bundle)
		}, 5*time.Second, 10*time.Millisecond)
	}

	s.Create(trustBundleConfig(s))

	osRoot := s.createSecrets(oldCA)
	assertPublished(oldCA)

	setCAs(osRoot, newCA, oldCA)
	s.Update(osRoot)
	assertPublished(oldCA + newCA)

	s.createNamespaces("monitoring")
	s.updateConfig(machineConfig(s, "monitoring"))
	s.assertPublished("monitoring", oldCA+newCA)

	s.EventuallyWithT(func(collect *assert.CollectT) {
		_, err := get()
		assert.True(collect, apierrors.IsNotFound(err), "%v", err)
	}, 5*time.Second, 10*time.Millisecond)
}

// TestTrustBundleNotServed checks that the ConfigMaps do not depend on ClusterTrustBundle.
func (s *MachineCASuite) TestTrustBundleNotServed() {
	s.serveTrustBundles()
	s.createNamespaces("monitoring")

	doc := k8s.NewKubeMachineCAConfigV1Alpha1()
	doc.MachineCAConfigMap.ConfigMapNamespaces = []string{"monitoring"}
	doc.MachineCAClusterTrustBundle = new(true)

	provider, err := container.New(doc)
	s.Require().NoError(err)

	cfg := config.NewMachineConfig(provider)

	s.Create(cfg)
	s.createSecrets(oldCA)
	s.assertPublished("monitoring", oldCA)

	s.Destroy(cfg)
	s.assertDeleted("monitoring")
}

func (s *MachineCASuite) TestTrustBundleTakeOver() {
	s.serveTrustBundles("v1beta1")

	bundles := s.client.CertificatesV1beta1().ClusterTrustBundles()

	_, err := bundles.Create(s.Ctx(), &certificatesv1beta1.ClusterTrustBundle{
		Name: constants.KubernetesMachineCATrustBundleName,
		Spec: certificatesv1beta1.ClusterTrustBundleSpec{TrustBundle: "mine"},
	}, metav1.CreateOptions{})
	s.Require().NoError(err)

	s.testTrustBundle(func() (string, error) {
		bundle, err := bundles.Get(s.Ctx(), constants.KubernetesMachineCATrustBundleName, metav1.GetOptions{})
		if err != nil {
			return "", err
		}

		return bundle.Spec.TrustBundle, nil
	})
}

func (s *MachineCASuite) TestTakeOver() {
	s.createNamespaces("unlabelled", "immutable")

	s.createConfigMap("unlabelled", func(configMap *corev1.ConfigMap) {
		configMap.Labels = map[string]string{"team": "monitoring"}
	})
	s.createConfigMap("immutable", func(configMap *corev1.ConfigMap) {
		configMap.Immutable = new(true)
	})

	// this is what kube-apiserver does
	s.client.PrependReactor("update", "configmaps", func(action clienttesting.Action) (bool, runtime.Object, error) {
		return action.GetNamespace() == "immutable", nil, errors.New("field is immutable when `immutable` is set")
	})

	s.createSecrets(oldCA)
	s.Create(machineConfig(s, "unlabelled", "immutable"))
	s.assertPublished("unlabelled", oldCA)
	s.assertPublished("immutable", oldCA)

	configMap, err := s.configMap("unlabelled")
	s.Require().NoError(err)
	s.Assert().Equal("monitoring", configMap.Labels["team"])

	// they have the labels now
	s.Destroy(machineConfig(s, "unlabelled", "immutable"))
	s.assertDeleted("unlabelled")
	s.assertDeleted("immutable")
}

// TestRemovedWhileDown checks that a node deletes what an earlier run has published.
func (s *MachineCASuite) TestRemovedWhileDown() {
	s.createNamespaces("monitoring", "foreign")
	s.createConfigMap("foreign", func(*corev1.ConfigMap) {})
	s.createConfigMap("monitoring", func(configMap *corev1.ConfigMap) {
		configMap.Labels = map[string]string{"app.kubernetes.io/managed-by": "heimdall", "app.kubernetes.io/component": "machine-ca"}
	})

	s.serveTrustBundles("v1beta1")

	bundles := s.client.CertificatesV1beta1().ClusterTrustBundles()

	_, err := bundles.Create(s.Ctx(), &certificatesv1beta1.ClusterTrustBundle{
		Name:   constants.KubernetesMachineCATrustBundleName,
		Labels: map[string]string{"app.kubernetes.io/managed-by": "heimdall", "app.kubernetes.io/component": "machine-ca"},
	}, metav1.CreateOptions{})
	s.Require().NoError(err)

	provider, err := container.New(k8s.NewKubePrismConfigV1Alpha1())
	s.Require().NoError(err)

	s.Create(config.NewMachineConfig(provider))
	osRoot := s.createSecrets(oldCA)

	s.EventuallyWithT(func(collect *assert.CollectT) {
		_, err := bundles.Get(s.Ctx(), constants.KubernetesMachineCATrustBundleName, metav1.GetOptions{})
		assert.True(collect, apierrors.IsNotFound(err), "%v", err)
	}, 5*time.Second, 10*time.Millisecond)

	s.assertDeleted("monitoring")
	s.assertPublished("foreign", "mine")

	s.client.ClearActions()
	setCAs(osRoot, newCA)
	s.Update(osRoot)

	// the check may still run when the next test replaces the client of the suite
	client := s.client

	s.Never(func() bool { return len(client.Actions()) > 0 }, 500*time.Millisecond, 50*time.Millisecond, "one look is enough")
}

// TestConflict checks that a write of another control plane node in between is not an error.
func (s *MachineCASuite) TestConflict() {
	s.createNamespaces("monitoring")

	conflicts := 2

	s.client.PrependReactor("update", "configmaps", func(clienttesting.Action) (bool, runtime.Object, error) {
		if conflicts == 0 {
			return false, nil, nil
		}

		conflicts--

		return true, nil, apierrors.NewConflict(schema.GroupResource{Resource: "configmaps"}, constants.KubernetesMachineCAConfigMapName, errors.New("changed"))
	})

	s.Create(machineConfig(s, "monitoring"))

	osRoot := s.createSecrets(oldCA)
	s.assertPublished("monitoring", oldCA)

	setCAs(osRoot, newCA)
	s.Update(osRoot)
	s.assertPublished("monitoring", newCA)
}

// TestResync checks what happens without a change on the node.
func TestMachineCAResync(t *testing.T) {
	t.Parallel()

	client := fake.NewClientset()
	ctrl := &kubeaccessctrl.MachineCAController{}
	logger := zaptest.NewLogger(t)

	publish := func(ctx context.Context) error {
		return ctrl.Publish(ctx, logger, client, []string{"monitoring"}, oldCA)
	}

	require.NoError(t, publish(t.Context()))

	configMap, err := client.CoreV1().ConfigMaps("monitoring").Get(t.Context(), constants.KubernetesMachineCAConfigMapName, metav1.GetOptions{})
	require.NoError(t, err)
	assert.NotContains(t, configMap.Data["ca.crt"], "private key")

	configMap.Data = map[string]string{"ca.crt": newCA, "other": "x"}
	configMap.Labels["team"] = "monitoring"

	_, err = client.CoreV1().ConfigMaps("monitoring").Update(t.Context(), configMap, metav1.UpdateOptions{})
	require.NoError(t, err)

	require.NoError(t, publish(t.Context()))

	configMap, err = client.CoreV1().ConfigMaps("monitoring").Get(t.Context(), constants.KubernetesMachineCAConfigMapName, metav1.GetOptions{})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"ca.crt": oldCA}, configMap.Data)
	assert.Equal(t, "monitoring", configMap.Labels["team"])

	client.ClearActions()
	require.NoError(t, publish(t.Context()))

	require.Len(t, client.Actions(), 1, "an up-to-date ConfigMap is only read")
	assert.Equal(t, "get", client.Actions()[0].GetVerb())
}

// TestMachineCACleanUp checks what happens without the document while kube-apiserver does not answer.
func TestMachineCACleanUp(t *testing.T) {
	t.Parallel()

	published := &corev1.ConfigMap{
		Name:      constants.KubernetesMachineCAConfigMapName,
		Namespace: "monitoring",
		Labels:    map[string]string{"app.kubernetes.io/managed-by": "heimdall", "app.kubernetes.io/component": "machine-ca"},
	}

	client := fake.NewClientset(published)
	ctrl := &kubeaccessctrl.MachineCAController{}
	logger := zaptest.NewLogger(t)
	failing := ""

	client.PrependReactor("*", "configmaps", func(action clienttesting.Action) (bool, runtime.Object, error) {
		return action.GetVerb() == failing, nil, errors.New("connection refused")
	})

	failing = "list"

	require.NoError(t, ctrl.CleanUp(t.Context(), logger, client), "kube-apiserver may start later")

	failing = "delete"

	require.ErrorContains(t, ctrl.CleanUp(t.Context(), logger, client), "connection refused")

	failing = ""

	require.NoError(t, ctrl.CleanUp(t.Context(), logger, client))

	_, err := client.CoreV1().ConfigMaps("monitoring").Get(t.Context(), constants.KubernetesMachineCAConfigMapName, metav1.GetOptions{})
	assert.True(t, apierrors.IsNotFound(err), "%v", err)
}

// TestMachineCAHiddenTrustBundle checks that a node deletes an old bundle which kube-apiserver serves only after an upgrade.
func TestMachineCAHiddenTrustBundle(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name       string
		namespaces []string
	}{
		{name: "without the document"},
		{name: "with ConfigMaps only", namespaces: []string{"monitoring"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			client := fake.NewClientset(&certificatesv1.ClusterTrustBundle{
				Name:   constants.KubernetesMachineCATrustBundleName,
				Labels: map[string]string{"app.kubernetes.io/managed-by": "heimdall", "app.kubernetes.io/component": "machine-ca"},
			})
			ctrl := &kubeaccessctrl.MachineCAController{}

			resync := func() []clienttesting.Action {
				client.ClearActions()
				require.NoError(t, ctrl.Resync(t.Context(), zaptest.NewLogger(t), client, test.namespaces, oldCA))

				return client.Actions()
			}

			getBundle := func() error {
				_, err := client.CertificatesV1().ClusterTrustBundles().Get(t.Context(), constants.KubernetesMachineCATrustBundleName, metav1.GetOptions{})

				return err
			}

			resync()

			for _, action := range resync() {
				assert.NotEqual(t, "list", action.GetVerb(), "the ConfigMaps in all namespaces are listed once")
			}

			require.NoError(t, getBundle(), "nothing can delete the bundle yet")

			client.Resources = []*metav1.APIResourceList{
				{GroupVersion: "certificates.k8s.io/v1", APIResources: []metav1.APIResource{{Name: "clustertrustbundles"}}},
			}

			resync()

			err := getBundle()
			assert.True(t, apierrors.IsNotFound(err), "%v", err)

			for _, action := range resync() {
				assert.Equal(t, "configmaps", action.GetResource().Resource, "one look at the served bundle is enough")
			}
		})
	}
}

func TestKubernetesClientTimeout(t *testing.T) {
	t.Parallel()

	release := make(chan struct{})

	server := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	t.Cleanup(server.Close)
	t.Cleanup(func() { close(release) })

	clientCA, err := x509.NewSelfSignedCertificateAuthority()
	require.NoError(t, err)

	kubeconfig, err := clientcmd.Write(clientcmdapi.Config{
		Clusters: map[string]*clientcmdapi.Cluster{"test": {
			Server:                   server.URL,
			CertificateAuthorityData: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}),
		}},
		AuthInfos:      map[string]*clientcmdapi.AuthInfo{"test": {ClientCertificateData: clientCA.CrtPEM, ClientKeyData: clientCA.KeyPEM}},
		Contexts:       map[string]*clientcmdapi.Context{"test": {Cluster: "test", AuthInfo: "test"}},
		CurrentContext: "test",
	})
	require.NoError(t, err)

	client, closeClient, err := kubeaccessctrl.NewKubernetesClient(string(kubeconfig), 100*time.Millisecond)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, closeClient()) })

	_, err = client.CoreV1().ConfigMaps("monitoring").Get(t.Context(), "test", metav1.GetOptions{})

	var timeout net.Error

	require.ErrorAs(t, err, &timeout)
	assert.True(t, timeout.Timeout(), "%v", err)
}
