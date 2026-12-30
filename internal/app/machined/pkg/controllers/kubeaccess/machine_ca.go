// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package kubeaccess

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/cosi-project/runtime/pkg/controller"
	"github.com/cosi-project/runtime/pkg/safe"
	"github.com/cosi-project/runtime/pkg/state"
	"github.com/siderolabs/crypto/x509"
	"github.com/siderolabs/gen/optional"
	"go.uber.org/zap"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	clientgo "k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"
	"k8s.io/client-go/util/retry"

	"github.com/siderolabs/talos/pkg/kubernetes"
	"github.com/siderolabs/talos/pkg/machinery/constants"
	"github.com/siderolabs/talos/pkg/machinery/resources/config"
	"github.com/siderolabs/talos/pkg/machinery/resources/secrets"
)

// machineCAResyncInterval is how often the ConfigMaps are checked without a change on the node.
//
// It repairs a ConfigMap somebody has changed, and creates one in a namespace that did not exist before.
const machineCAResyncInterval = time.Minute

const (
	machineCADescriptionAnnotation = "kubernetes.io/description"
	machineCADescription           = "Certificates of the machine CAs the nodes accept. Use them to verify the certificates of the nodes."
)

// machineCALabels mark the ConfigMaps this controller owns.
var machineCALabels = map[string]string{
	"app.kubernetes.io/managed-by": "heimdall",
	"app.kubernetes.io/component":  "machine-ca",
}

// MachineCAController publishes the certificates of the machine CA in ConfigMaps.
//
// Every control plane node does it, and all of them write the same content. While the machine CA is rotated,
// the nodes differ for a moment, and the ConfigMaps follow the node which was changed last.
type MachineCAController struct {
	// NewKubernetesClient is replaced in the tests.
	NewKubernetesClient func(kubeconfig string) (client clientgo.Interface, closeClient func() error, err error)

	// published is set while there may be ConfigMaps to delete when the configuration goes away.
	published bool
	// skipped holds the reasons already logged, by namespace.
	skipped map[string]string
}

// Name implements controller.Controller interface.
func (ctrl *MachineCAController) Name() string {
	return "kubeaccess.MachineCAController"
}

// Inputs implements controller.Controller interface.
func (ctrl *MachineCAController) Inputs() []controller.Input {
	return []controller.Input{
		{
			Namespace: config.NamespaceName,
			Type:      config.MachineConfigType,
			ID:        optional.Some(config.ActiveID),
			Kind:      controller.InputWeak,
		},
		{
			Namespace: secrets.NamespaceName,
			Type:      secrets.OSRootType,
			ID:        optional.Some(secrets.OSRootID),
			Kind:      controller.InputWeak,
		},
		{
			Namespace: secrets.NamespaceName,
			Type:      secrets.KubernetesType,
			ID:        optional.Some(secrets.KubernetesID),
			Kind:      controller.InputWeak,
		},
	}
}

// Outputs implements controller.Controller interface.
func (ctrl *MachineCAController) Outputs() []controller.Output {
	return nil
}

// Run implements controller.Controller interface.
func (ctrl *MachineCAController) Run(ctx context.Context, r controller.Runtime, logger *zap.Logger) error {
	if ctrl.NewKubernetesClient == nil {
		ctrl.NewKubernetesClient = newKubernetesClient
	}

	ticker := time.NewTicker(machineCAResyncInterval)
	defer ticker.Stop()

	for {
		var changed bool

		select {
		case <-ctx.Done():
			return nil
		case <-r.EventCh():
			changed = true
		case <-ticker.C:
		}

		if err := ctrl.reconcile(ctx, r, logger, changed); err != nil {
			return err
		}

		r.ResetRestartBackoff()
	}
}

func newKubernetesClient(kubeconfig string) (clientgo.Interface, func() error, error) {
	restConfig, err := clientcmd.RESTConfigFromKubeConfig([]byte(kubeconfig))
	if err != nil {
		return nil, nil, fmt.Errorf("error loading kubeconfig: %w", err)
	}

	client, err := kubernetes.NewForConfig(restConfig)
	if err != nil {
		return nil, nil, fmt.Errorf("error building Kubernetes client: %w", err)
	}

	return client, client.Close, nil
}

func (ctrl *MachineCAController) reconcile(ctx context.Context, r controller.Reader, logger *zap.Logger, changed bool) error {
	namespaces, err := machineCANamespaces(ctx, r)
	if err != nil {
		return err
	}

	if len(namespaces) == 0 && !ctrl.published {
		return nil
	}

	bundle, kubeconfig, err := machineCASecrets(ctx, r)
	if err != nil {
		if state.IsNotFoundError(err) {
			return nil
		}

		return err
	}

	client, closeClient, err := ctrl.NewKubernetesClient(kubeconfig)
	if err != nil {
		return err
	}

	defer closeClient() //nolint:errcheck

	return ctrl.sync(ctx, logger, client, namespaces, bundle, changed)
}

func (ctrl *MachineCAController) sync(ctx context.Context, logger *zap.Logger, client clientgo.Interface, namespaces []string, bundle string, changed bool) error {
	// it stays set when something fails below, so that the next attempt deletes what was published
	ctrl.published = true

	if err := ctrl.publish(ctx, logger, client, namespaces, bundle); err != nil {
		return err
	}

	// listing covers all namespaces, so it is not done on every resync
	if changed || len(namespaces) == 0 {
		if err := deleteStaleMachineCAs(ctx, logger, client, namespaces); err != nil {
			return err
		}
	}

	ctrl.published = len(namespaces) > 0

	return nil
}

// machineCASecrets returns a not found error until the node has all secrets.
func machineCASecrets(ctx context.Context, r controller.Reader) (bundle, kubeconfig string, err error) {
	osRoot, err := safe.ReaderGetByID[*secrets.OSRoot](ctx, r, secrets.OSRootID)
	if err != nil {
		return "", "", fmt.Errorf("error getting machine CA: %w", err)
	}

	kubernetesSecrets, err := safe.ReaderGetByID[*secrets.Kubernetes](ctx, r, secrets.KubernetesID)
	if err != nil {
		return "", "", fmt.Errorf("error getting Kubernetes secrets: %w", err)
	}

	return machineCABundle(osRoot.TypedSpec().AcceptedCAs), kubernetesSecrets.TypedSpec().LocalhostAdminKubeconfig, nil
}

func machineCANamespaces(ctx context.Context, r controller.Reader) ([]string, error) {
	machineConfig, err := safe.ReaderGetByID[*config.MachineConfig](ctx, r, config.ActiveID)
	if err != nil {
		if state.IsNotFoundError(err) {
			return nil, nil
		}

		return nil, fmt.Errorf("error getting machine config: %w", err)
	}

	machineCAConfig := machineConfig.Config().K8sMachineCAConfig()
	if machineCAConfig == nil {
		return nil, nil
	}

	return machineCAConfig.ConfigMapNamespaces(), nil
}

// machineCABundle returns the same text on every node, whatever the order of the CAs in its configuration is.
func machineCABundle(cas []*x509.PEMEncodedCertificate) string {
	certificates := make([]string, 0, len(cas))

	for _, ca := range cas {
		if certificate := strings.TrimSpace(string(ca.Crt)); certificate != "" {
			certificates = append(certificates, certificate+"\n")
		}
	}

	slices.Sort(certificates)

	return strings.Join(slices.Compact(certificates), "")
}

// publish goes on with the other namespaces when one of them fails.
func (ctrl *MachineCAController) publish(ctx context.Context, logger *zap.Logger, client clientgo.Interface, namespaces []string, bundle string) error {
	if bundle == "" {
		return nil
	}

	var errs error

	skipped := map[string]string{}

	for _, namespace := range namespaces {
		reason, err := publishMachineCA(ctx, logger, client, namespace, bundle)
		if err != nil {
			errs = errors.Join(errs, fmt.Errorf("error publishing machine CA to namespace %q: %w", namespace, err))
		}

		if reason == "" {
			continue
		}

		skipped[namespace] = reason

		if ctrl.skipped[namespace] != reason {
			logger.Warn("machine CA is not published", zap.String("namespace", namespace), zap.String("reason", reason))
		}
	}

	ctrl.skipped = skipped

	return errs
}

// publishMachineCA returns a reason when the namespace can't get the ConfigMap for now.
func publishMachineCA(ctx context.Context, logger *zap.Logger, client clientgo.Interface, namespace, bundle string) (string, error) {
	var reason string

	// another control plane node may write at the same time
	conflict := func(err error) bool {
		return apierrors.IsConflict(err) || apierrors.IsAlreadyExists(err)
	}

	err := retry.OnError(retry.DefaultRetry, conflict, func() error {
		var err error

		reason, err = ensureMachineCAConfigMap(ctx, logger, client, namespace, bundle)

		return err
	})

	return reason, err //nolint:wrapcheck // wrapped by the caller
}

func ensureMachineCAConfigMap(ctx context.Context, logger *zap.Logger, client clientgo.Interface, namespace, bundle string) (string, error) {
	configMaps := client.CoreV1().ConfigMaps(namespace)
	data := map[string]string{constants.KubernetesMachineCAConfigMapKey: bundle}

	existing, err := configMaps.Get(ctx, constants.KubernetesMachineCAConfigMapName, metav1.GetOptions{})
	if err != nil && !apierrors.IsNotFound(err) {
		return "", fmt.Errorf("error getting ConfigMap: %w", err)
	}

	if err != nil {
		_, err = configMaps.Create(ctx, &corev1.ConfigMap{
			Name:        constants.KubernetesMachineCAConfigMapName,
			Namespace:   namespace,
			Labels:      maps.Clone(machineCALabels),
			Annotations: map[string]string{machineCADescriptionAnnotation: machineCADescription},
			Data:        data,
		}, metav1.CreateOptions{})

		switch {
		case apierrors.IsNotFound(err), apierrors.HasStatusCause(err, corev1.NamespaceTerminatingCause):
			return "the namespace does not exist", nil
		case err != nil:
			return "", fmt.Errorf("error creating ConfigMap: %w", err)
		}

		logger.Info("published machine CA", zap.String("namespace", namespace))

		return "", nil
	}

	if !labels.SelectorFromSet(machineCALabels).Matches(labels.Set(existing.Labels)) {
		return "there is another ConfigMap with the name " + constants.KubernetesMachineCAConfigMapName, nil
	}

	if maps.Equal(existing.Data, data) && len(existing.BinaryData) == 0 {
		return "", nil
	}

	updated := existing.DeepCopy()
	updated.Data = data
	updated.BinaryData = nil

	if _, err = configMaps.Update(ctx, updated, metav1.UpdateOptions{}); err != nil {
		return "", fmt.Errorf("error updating ConfigMap: %w", err)
	}

	logger.Info("updated machine CA", zap.String("namespace", namespace))

	return "", nil
}

// deleteStaleMachineCAs deletes the ConfigMaps in namespaces which are not configured anymore.
//
// Nobody would update them, and their readers would go on trusting a CA after it was rotated out.
func deleteStaleMachineCAs(ctx context.Context, logger *zap.Logger, client clientgo.Interface, namespaces []string) error {
	configMaps, err := client.CoreV1().ConfigMaps(metav1.NamespaceAll).List(ctx, metav1.ListOptions{
		LabelSelector: labels.SelectorFromSet(machineCALabels).String(),
	})
	if err != nil {
		return fmt.Errorf("error listing ConfigMaps with the machine CA: %w", err)
	}

	for _, configMap := range configMaps.Items {
		if configMap.Name != constants.KubernetesMachineCAConfigMapName || slices.Contains(namespaces, configMap.Namespace) {
			continue
		}

		if err = client.CoreV1().ConfigMaps(configMap.Namespace).Delete(ctx, configMap.Name, metav1.DeleteOptions{
			Preconditions: metav1.NewUIDPreconditions(string(configMap.UID)),
		}); err != nil && !apierrors.IsNotFound(err) && !apierrors.IsConflict(err) {
			return fmt.Errorf("error deleting machine CA from namespace %q: %w", configMap.Namespace, err)
		}

		logger.Info("deleted machine CA", zap.String("namespace", configMap.Namespace))
	}

	return nil
}
