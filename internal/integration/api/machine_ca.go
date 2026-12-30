// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

//go:build integration_api

package api

import (
	"bytes"
	"context"
	"crypto/tls"
	stdx509 "crypto/x509"
	"errors"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cosi-project/runtime/pkg/safe"
	"github.com/siderolabs/crypto/x509"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/siderolabs/talos/internal/integration/base"
	machineapi "github.com/siderolabs/talos/pkg/machinery/api/machine"
	"github.com/siderolabs/talos/pkg/machinery/client"
	"github.com/siderolabs/talos/pkg/machinery/config"
	"github.com/siderolabs/talos/pkg/machinery/config/generate/secrets"
	"github.com/siderolabs/talos/pkg/machinery/config/machine"
	"github.com/siderolabs/talos/pkg/machinery/config/types/k8s"
	"github.com/siderolabs/talos/pkg/machinery/config/types/v1alpha1"
	"github.com/siderolabs/talos/pkg/machinery/constants"
	secretsres "github.com/siderolabs/talos/pkg/machinery/resources/secrets"
)

// machineCATimeout covers the interval in which the node looks for a namespace that did not exist before.
const machineCATimeout = 2 * time.Minute

// machineCARestartTimeout also covers a restart of kube-apiserver.
const machineCARestartTimeout = 5 * time.Minute

// MachineCASuite verifies that the machine CA is published to Kubernetes.
type MachineCASuite struct {
	base.K8sSuite

	ctx       context.Context //nolint:containedctx
	ctxCancel context.CancelFunc
}

// SuiteName implements base.NamedSuite.
func (suite *MachineCASuite) SuiteName() string {
	return "api.MachineCASuite"
}

// SetupTest makes sure that calls of the test have a timeout.
func (suite *MachineCASuite) SetupTest() {
	suite.ctx, suite.ctxCancel = context.WithTimeout(context.Background(), 15*time.Minute)

	suite.AssertClusterHealthy(suite.ctx)
}

// TearDownTest releases the context of the test.
func (suite *MachineCASuite) TearDownTest() {
	if suite.ctxCancel != nil {
		suite.ctxCancel()
	}
}

// TestPublish goes through the life of the ConfigMap, including a second CA as it is during a rotation.
func (suite *MachineCASuite) TestPublish() {
	namespace := fmt.Sprintf("machine-ca-%d", time.Now().UnixNano())
	controlPlanes := suite.DiscoverNodeInternalIPsByType(suite.ctx, machine.TypeControlPlane)
	suite.Require().NotEmpty(controlPlanes)

	doc := k8s.NewKubeMachineCAConfigV1Alpha1()
	doc.MachineCAConfigMap.ConfigMapNamespaces = []string{namespace}

	suite.addDocument(controlPlanes, doc)

	// the nodes know the namespace before it exists
	suite.createNamespace(namespace)

	accepted := suite.acceptedCAs(controlPlanes[0])

	bundle := suite.waitForMachineCA(namespace, accepted)
	suite.assertVerifiesNodes(bundle)

	suite.T().Log("replacing the ConfigMap with one that nobody can update")

	configMaps := suite.Clientset.CoreV1().ConfigMaps(namespace)

	suite.Require().NoError(configMaps.Delete(suite.ctx, constants.KubernetesMachineCAConfigMapName, metav1.DeleteOptions{}))

	// a node might have created it again already
	_, err := configMaps.Create(suite.ctx, &corev1.ConfigMap{
		Name:      constants.KubernetesMachineCAConfigMapName,
		Data:      map[string]string{constants.KubernetesMachineCAConfigMapKey: "not a CA"},
		Immutable: new(true),
	}, metav1.CreateOptions{})
	if !apierrors.IsAlreadyExists(err) {
		suite.Require().NoError(err)
	}

	suite.waitForMachineCA(namespace, accepted)

	suite.T().Log("adding another CA")

	otherCA, err := secrets.NewTalosCA(time.Now(), config.TalosVersionCurrent)
	suite.Require().NoError(err)

	other := &x509.PEMEncodedCertificate{Crt: otherCA.CrtPEM}

	suite.patchAcceptedCAs(controlPlanes, func(cas []*x509.PEMEncodedCertificate) []*x509.PEMEncodedCertificate {
		return append(cas, other)
	})

	bundle = suite.waitForMachineCA(namespace, append(slices.Clone(accepted), other))
	suite.assertVerifiesNodes(bundle)

	suite.T().Log("removing it again")

	suite.patchAcceptedCAs(controlPlanes, func(cas []*x509.PEMEncodedCertificate) []*x509.PEMEncodedCertificate {
		return slices.DeleteFunc(cas, func(ca *x509.PEMEncodedCertificate) bool { return bytes.Equal(ca.Crt, other.Crt) })
	})

	suite.waitForMachineCA(namespace, accepted)

	for _, node := range controlPlanes {
		suite.RemoveMachineConfigDocuments(client.WithNode(suite.ctx, node), k8s.KubeMachineCAConfig)
	}

	suite.Require().EventuallyWithT(func(collect *assert.CollectT) {
		_, err := suite.Clientset.CoreV1().ConfigMaps(namespace).Get(suite.ctx, constants.KubernetesMachineCAConfigMapName, metav1.GetOptions{})
		assert.True(collect, apierrors.IsNotFound(err), "%v", err)
	}, machineCATimeout, time.Second, "the ConfigMap stays after the document is removed")
}

// TestLeftover checks that a node which has started without the document deletes a ConfigMap from before.
func (suite *MachineCASuite) TestLeftover() {
	if testing.Short() {
		suite.T().Skip("skipping in short mode")
	}

	if !suite.Capabilities().SupportsReboot {
		suite.T().Skip("cluster doesn't support reboots")
	}

	namespace := fmt.Sprintf("machine-ca-leftover-%d", time.Now().UnixNano())
	suite.createNamespace(namespace)

	configMaps := suite.Clientset.CoreV1().ConfigMaps(namespace)

	_, err := configMaps.Create(suite.ctx, &corev1.ConfigMap{
		Name:   constants.KubernetesMachineCAConfigMapName,
		Labels: map[string]string{"app.kubernetes.io/managed-by": "heimdall", "app.kubernetes.io/component": "machine-ca"},
		Data:   map[string]string{constants.KubernetesMachineCAConfigMapKey: "an old CA"},
	}, metav1.CreateOptions{})
	suite.Require().NoError(err)

	suite.AssertRebooted(
		suite.ctx, suite.RandomDiscoveredNodeInternalIP(machine.TypeControlPlane), func(nodeCtx context.Context) error {
			return base.IgnoreGRPCUnavailable(suite.Client.Reboot(nodeCtx))
		}, 10*time.Minute,
		suite.CleanupFailedPods,
	)

	suite.Require().EventuallyWithT(func(collect *assert.CollectT) {
		_, err := configMaps.Get(suite.ctx, constants.KubernetesMachineCAConfigMapName, metav1.GetOptions{})
		assert.True(collect, apierrors.IsNotFound(err), "%v", err)
	}, machineCATimeout, time.Second, "the ConfigMap from before the reboot stays")
}

func (suite *MachineCASuite) createNamespace(name string) {
	_, err := suite.Clientset.CoreV1().Namespaces().Create(suite.ctx, &corev1.Namespace{Name: name}, metav1.CreateOptions{})
	suite.Require().NoError(err)

	suite.T().Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()

		suite.Assert().NoError(suite.Clientset.CoreV1().Namespaces().Delete(cleanupCtx, name, metav1.DeleteOptions{}))
	})
}

// TestTrustBundle mounts the published bundle into a pod.
//
// With Kubernetes 1.33 to 1.36 the document switches the feature on, so kube-apiserver and kubelet restart.
func (suite *MachineCASuite) TestTrustBundle() {
	controlPlanes := suite.DiscoverNodeInternalIPsByType(suite.ctx, machine.TypeControlPlane)
	suite.Require().NotEmpty(controlPlanes)

	nodes := suite.DiscoverNodeInternalIPs(suite.ctx)

	doc := k8s.NewKubeMachineCAConfigV1Alpha1()
	doc.MachineCAClusterTrustBundle = new(true)

	suite.addDocument(nodes, doc)

	var bundle *unstructured.Unstructured

	getBundle := func() error {
		mapping, err := suite.Mapper.RESTMapping(schema.GroupKind{Group: "certificates.k8s.io", Kind: "ClusterTrustBundle"})
		if err != nil {
			suite.Mapper.Reset()

			return fmt.Errorf("finding ClusterTrustBundle: %w", err)
		}

		bundle, err = suite.DynamicClient.Resource(mapping.Resource).Get(suite.ctx, constants.KubernetesMachineCATrustBundleName, metav1.GetOptions{})

		return err //nolint:wrapcheck // the caller looks at the reason
	}

	suite.Require().EventuallyWithT(func(collect *assert.CollectT) {
		assert.NoError(collect, getBundle())
	}, machineCARestartTimeout, time.Second, "the ClusterTrustBundle is not published")

	published, found, err := unstructured.NestedString(bundle.Object, "spec", "trustBundle")
	suite.Require().NoError(err)
	suite.Require().True(found)

	suite.AssertClusterHealthy(suite.ctx)

	mounted := suite.readTrustBundleInPod()

	for _, ca := range suite.acceptedCAs(controlPlanes[0]) {
		suite.Assert().Contains(published, string(ca.Crt))
		suite.Assert().Contains(mounted, strings.TrimSpace(string(ca.Crt)))
	}

	pool := stdx509.NewCertPool()
	suite.Require().True(pool.AppendCertsFromPEM([]byte(mounted)))
	suite.assertVerifiesNodes(pool)

	for _, node := range nodes {
		suite.RemoveMachineConfigDocuments(client.WithNode(suite.ctx, node), k8s.KubeMachineCAConfig)
	}

	suite.Require().EventuallyWithT(func(collect *assert.CollectT) {
		// kube-apiserver up to 1.36 stops serving the bundle at all
		err := getBundle()
		assert.True(collect, apierrors.IsNotFound(err) || meta.IsNoMatchError(errors.Unwrap(err)), "%v", err)
	}, machineCARestartTimeout, time.Second, "the ClusterTrustBundle stays after the document is removed")
}

func (suite *MachineCASuite) readTrustBundleInPod() string {
	const (
		namespace = "default"
		mountPath = "/machine-ca"
		file      = "ca.crt"
	)

	pods := suite.Clientset.CoreV1().Pods(namespace)

	pod, err := pods.Create(suite.ctx, &corev1.Pod{
		GenerateName: "machine-ca-",
		Spec: corev1.PodSpec{
			RestartPolicy: corev1.RestartPolicyNever,
			Containers: []corev1.Container{
				{
					Name:         "read",
					Image:        "alpine",
					Command:      []string{"cat", mountPath + "/" + file},
					VolumeMounts: []corev1.VolumeMount{{Name: "machine-ca", MountPath: mountPath}},
				},
			},
			Volumes: []corev1.Volume{
				{
					Name: "machine-ca",
					Projected: &corev1.ProjectedVolumeSource{
						Sources: []corev1.VolumeProjection{
							{
								ClusterTrustBundle: &corev1.ClusterTrustBundleProjection{
									Name: new(constants.KubernetesMachineCATrustBundleName),
									Path: file,
								},
							},
						},
					},
				},
			},
		},
	}, metav1.CreateOptions{})
	suite.Require().NoError(err)

	defer pods.Delete(suite.ctx, pod.Name, metav1.DeleteOptions{}) //nolint:errcheck

	suite.Require().EventuallyWithT(func(collect *assert.CollectT) {
		current, err := pods.Get(suite.ctx, pod.Name, metav1.GetOptions{})
		require.NoError(collect, err)

		assert.Equal(collect, corev1.PodSucceeded, current.Status.Phase)
	}, machineCATimeout, time.Second, "the pod can't mount the ClusterTrustBundle")

	logs, err := pods.GetLogs(pod.Name, &corev1.PodLogOptions{}).DoRaw(suite.ctx)
	suite.Require().NoError(err)

	return string(logs)
}

func (suite *MachineCASuite) addDocument(nodes []string, doc *k8s.KubeMachineCAConfigV1Alpha1) {
	for _, node := range nodes {
		nodeCtx := client.WithNode(suite.ctx, node)

		original, err := suite.ReadConfigFromNode(nodeCtx)
		suite.Require().NoError(err)

		originalBytes, err := original.Bytes()
		suite.Require().NoError(err)

		suite.RestoreMachineConfigOnCleanup(node, originalBytes, nil)
		suite.PatchMachineConfig(nodeCtx, doc)
	}
}

func (suite *MachineCASuite) acceptedCAs(node string) []*x509.PEMEncodedCertificate {
	osRoot, err := safe.StateGetByID[*secretsres.OSRoot](client.WithNode(suite.ctx, node), suite.Client.State(), secretsres.OSRootID)
	suite.Require().NoError(err)

	return osRoot.TypedSpec().AcceptedCAs
}

func (suite *MachineCASuite) patchAcceptedCAs(nodes []string, patch func([]*x509.PEMEncodedCertificate) []*x509.PEMEncodedCertificate) {
	for _, node := range nodes {
		suite.UpdateMachineConfig(
			client.WithNode(suite.ctx, node),
			func(*machineapi.ApplyConfigurationRequest) {},
			func(cfg config.Provider) (config.Provider, error) {
				return cfg.PatchV1Alpha1(func(c *v1alpha1.Config) error {
					c.MachineConfig.MachineAcceptedCAs = patch(c.MachineConfig.MachineAcceptedCAs)

					return nil
				})
			},
		)
	}
}

// waitForMachineCA waits until the ConfigMap has the expected CAs and nothing else.
func (suite *MachineCASuite) waitForMachineCA(namespace string, expected []*x509.PEMEncodedCertificate) *stdx509.CertPool {
	var published string

	suite.Require().EventuallyWithT(func(collect *assert.CollectT) {
		configMap, err := suite.Clientset.CoreV1().ConfigMaps(namespace).Get(suite.ctx, constants.KubernetesMachineCAConfigMapName, metav1.GetOptions{})
		require.NoError(collect, err)

		published = configMap.Data[constants.KubernetesMachineCAConfigMapKey]
		length := 0

		for _, ca := range expected {
			assert.Contains(collect, published, string(ca.Crt))

			length += len(ca.Crt)
		}

		assert.Len(collect, published, length)
	}, machineCATimeout, time.Second, "the machine CA is not published")

	pool := stdx509.NewCertPool()
	suite.Require().True(pool.AppendCertsFromPEM([]byte(published)))

	return pool
}

// assertVerifiesNodes checks the certificate of the node API on every node, as a client in the cluster would.
func (suite *MachineCASuite) assertVerifiesNodes(pool *stdx509.CertPool) {
	for _, node := range suite.DiscoverNodeInternalIPs(suite.ctx) {
		suite.Assert().NoError(suite.handshake(node, pool), "node %s", node)

		var unknownAuthority stdx509.UnknownAuthorityError

		suite.Assert().ErrorAs(suite.handshake(node, stdx509.NewCertPool()), &unknownAuthority, "node %s", node)
	}
}

func (suite *MachineCASuite) handshake(node string, pool *stdx509.CertPool) error {
	ctx, cancel := context.WithTimeout(suite.ctx, 15*time.Second)
	defer cancel()

	dialer := &tls.Dialer{Config: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS13}}

	conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(node, strconv.Itoa(constants.ApidPort)))
	if err != nil {
		return fmt.Errorf("connecting to %s: %w", node, err)
	}

	return conn.Close() //nolint:wrapcheck
}

func init() {
	allSuites = append(allSuites, new(MachineCASuite))
}
