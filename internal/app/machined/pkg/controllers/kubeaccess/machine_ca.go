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
	"github.com/siderolabs/go-pointer"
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

// machineCARequestTimeout is the limit for one request to Kubernetes, so that a kube-apiserver which hangs does not block the controller.
const machineCARequestTimeout = 15 * time.Second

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

	// noConfigMaps is set when no namespace is configured and there is no ConfigMap left to delete.
	//
	// It is not set at the start: the configuration may have gone away together with the last run of this controller.
	noConfigMaps bool
	// noTrustBundle is the same for the ClusterTrustBundle.
	noTrustBundle bool
	// skipped holds the reasons already logged, by target.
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
		ctrl.NewKubernetesClient = func(kubeconfig string) (clientgo.Interface, func() error, error) {
			return newKubernetesClient(kubeconfig, machineCARequestTimeout)
		}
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

func newKubernetesClient(kubeconfig string, timeout time.Duration) (clientgo.Interface, func() error, error) {
	restConfig, err := clientcmd.RESTConfigFromKubeConfig([]byte(kubeconfig))
	if err != nil {
		return nil, nil, fmt.Errorf("error loading kubeconfig: %w", err)
	}

	restConfig.Timeout = timeout

	client, err := kubernetes.NewForConfig(restConfig)
	if err != nil {
		return nil, nil, fmt.Errorf("error building Kubernetes client: %w", err)
	}

	return client, client.Close, nil
}

// machineCATargets is where the machine CA has to be published.
type machineCATargets struct {
	namespaces  []string
	trustBundle bool
}

func (targets machineCATargets) empty() bool {
	return len(targets.namespaces) == 0 && !targets.trustBundle
}

func (ctrl *MachineCAController) reconcile(ctx context.Context, r controller.Reader, logger *zap.Logger, changed bool) error {
	targets, err := getMachineCATargets(ctx, r)
	if err != nil {
		return err
	}

	if targets.empty() && ctrl.noConfigMaps && ctrl.noTrustBundle {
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

	return ctrl.sync(ctx, logger, client, targets, bundle, changed)
}

func (ctrl *MachineCAController) sync(ctx context.Context, logger *zap.Logger, client clientgo.Interface, targets machineCATargets, bundle string, changed bool) error {
	if !targets.empty() {
		ctrl.noConfigMaps = false
	}

	if targets.trustBundle {
		ctrl.noTrustBundle = false
	}

	return errors.Join(
		ctrl.publish(ctx, logger, client, targets, bundle),
		ctrl.cleanUp(ctx, logger, client, targets, changed),
	)
}

func (ctrl *MachineCAController) cleanUp(ctx context.Context, logger *zap.Logger, client clientgo.Interface, targets machineCATargets, changed bool) error {
	var errs error

	// listing covers all namespaces, so it is not done on every resync
	if (changed || targets.empty()) && !ctrl.noConfigMaps {
		errs = ctrl.cleanUpConfigMaps(ctx, logger, client, targets)
	}

	if !targets.trustBundle && (changed || !ctrl.noTrustBundle) {
		errs = errors.Join(errs, ctrl.cleanUpTrustBundle(ctx, logger, client, targets))
	}

	return errs
}

func (ctrl *MachineCAController) cleanUpConfigMaps(ctx context.Context, logger *zap.Logger, client clientgo.Interface, targets machineCATargets) error {
	stale, err := staleMachineCAs(ctx, client, targets.namespaces)
	if err != nil {
		return ignoreWithoutTargets(logger, targets, err)
	}

	if err := deleteMachineCAs(ctx, logger, client, stale); err != nil {
		return err
	}

	ctrl.noConfigMaps = targets.empty()

	return nil
}

// cleanUpTrustBundle deletes the bundle as soon as kube-apiserver serves it.
//
// Kubernetes 1.33 to 1.36 do not serve bundles without the feature gates, and the gates go away together with
// the configuration. A bundle which is still in etcd then shows up again after an upgrade to 1.37.
func (ctrl *MachineCAController) cleanUpTrustBundle(ctx context.Context, logger *zap.Logger, client clientgo.Interface, targets machineCATargets) error {
	target, err := newTrustBundle(client)
	if err != nil {
		return ignoreWithoutTargets(logger, targets, err)
	}

	if target == nil {
		return nil
	}

	if err := target.remove(ctx, logger); err != nil {
		return err
	}

	ctrl.noTrustBundle = true

	return nil
}

// ignoreWithoutTargets hides an error from a node which publishes nothing.
//
// kube-apiserver starts later than this controller, and most clusters do not use it at all.
func ignoreWithoutTargets(logger *zap.Logger, targets machineCATargets, err error) error {
	if !targets.empty() {
		return err
	}

	logger.Debug("can't look for an old machine CA in Kubernetes yet", zap.Error(err))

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

func getMachineCATargets(ctx context.Context, r controller.Reader) (machineCATargets, error) {
	machineConfig, err := safe.ReaderGetByID[*config.MachineConfig](ctx, r, config.ActiveID)
	if err != nil {
		if state.IsNotFoundError(err) {
			return machineCATargets{}, nil
		}

		return machineCATargets{}, fmt.Errorf("error getting machine config: %w", err)
	}

	machineCAConfig := machineConfig.Config().K8sMachineCAConfig()
	if machineCAConfig == nil {
		return machineCATargets{}, nil
	}

	return machineCATargets{
		namespaces:  machineCAConfig.ConfigMapNamespaces(),
		trustBundle: machineCAConfig.ClusterTrustBundle(),
	}, nil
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

// publish goes on with the other targets when one of them fails.
func (ctrl *MachineCAController) publish(ctx context.Context, logger *zap.Logger, client clientgo.Interface, targets machineCATargets, bundle string) error {
	if bundle == "" {
		return nil
	}

	var errs error

	skipped := map[string]string{}

	for _, namespace := range targets.namespaces {
		reason, err := publishConfigMap(ctx, logger, client, namespace, bundle)
		errs = errors.Join(errs, err)

		if reason != "" {
			skipped["namespace "+namespace] = reason
		}
	}

	if targets.trustBundle {
		reason, err := publishTrustBundle(ctx, logger, client, bundle)
		errs = errors.Join(errs, err)

		if reason != "" {
			skipped["ClusterTrustBundle"] = reason
		}
	}

	for target, reason := range skipped {
		if ctrl.skipped[target] != reason {
			logger.Warn("machine CA is not published", zap.String("target", target), zap.String("reason", reason))
		}
	}

	ctrl.skipped = skipped

	return errs
}

// retryOnConflict tries again when another control plane node writes at the same time.
func retryOnConflict(fn func() error) error {
	conflict := func(err error) bool {
		return apierrors.IsConflict(err) || apierrors.IsAlreadyExists(err)
	}

	return retry.OnError(retry.DefaultRetry, conflict, fn) //nolint:wrapcheck // fn wraps its errors
}

// publishConfigMap returns a reason when the namespace can't get the ConfigMap for now.
func publishConfigMap(ctx context.Context, logger *zap.Logger, client clientgo.Interface, namespace, bundle string) (string, error) {
	var reason string

	err := retryOnConflict(func() error {
		var err error

		reason, err = ensureMachineCAConfigMap(ctx, logger, client, namespace, bundle)

		return err
	})
	if err != nil {
		return "", fmt.Errorf("error publishing machine CA to namespace %q: %w", namespace, err)
	}

	return reason, nil
}

func ensureMachineCAConfigMap(ctx context.Context, logger *zap.Logger, client clientgo.Interface, namespace, bundle string) (string, error) {
	existing, err := client.CoreV1().ConfigMaps(namespace).Get(ctx, constants.KubernetesMachineCAConfigMapName, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return createMachineCAConfigMap(ctx, logger, client, namespace, bundle)
	}

	if err != nil {
		return "", fmt.Errorf("error getting ConfigMap: %w", err)
	}

	owned := ownsMachineCA(&existing.ObjectMeta)
	upToDate := maps.Equal(existing.Data, machineCAData(bundle)) && len(existing.BinaryData) == 0

	if !owned {
		// The name is reserved in the configured namespaces, as it is for kube-root-ca.crt. Otherwise somebody could remove
		// the labels and keep a CA of their own there.
		logger.Warn("taking over a ConfigMap without the labels of the machine CA", zap.String("namespace", namespace))
	}

	switch {
	case owned && upToDate:
		return "", nil
	case !upToDate && pointer.SafeDeref(existing.Immutable):
		if err := deleteMachineCAs(ctx, logger, client, []corev1.ConfigMap{*existing}); err != nil {
			return "", err
		}

		return createMachineCAConfigMap(ctx, logger, client, namespace, bundle)
	default:
		return "", updateMachineCAConfigMap(ctx, logger, client, existing, bundle)
	}
}

func updateMachineCAConfigMap(ctx context.Context, logger *zap.Logger, client clientgo.Interface, existing *corev1.ConfigMap, bundle string) error {
	updated := existing.DeepCopy()
	updated.Data = machineCAData(bundle)
	updated.BinaryData = nil

	if updated.Labels == nil {
		updated.Labels = map[string]string{}
	}

	maps.Copy(updated.Labels, machineCALabels)

	if _, err := client.CoreV1().ConfigMaps(existing.Namespace).Update(ctx, updated, metav1.UpdateOptions{}); err != nil {
		return fmt.Errorf("error updating ConfigMap: %w", err)
	}

	logger.Info("updated machine CA", zap.String("namespace", existing.Namespace))

	return nil
}

func createMachineCAConfigMap(ctx context.Context, logger *zap.Logger, client clientgo.Interface, namespace, bundle string) (string, error) {
	_, err := client.CoreV1().ConfigMaps(namespace).Create(ctx, &corev1.ConfigMap{
		Name:        constants.KubernetesMachineCAConfigMapName,
		Namespace:   namespace,
		Labels:      maps.Clone(machineCALabels),
		Annotations: map[string]string{machineCADescriptionAnnotation: machineCADescription},
		Data:        machineCAData(bundle),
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

func machineCAData(bundle string) map[string]string {
	return map[string]string{constants.KubernetesMachineCAConfigMapKey: bundle}
}

// staleMachineCAs returns the ConfigMaps in namespaces which are not configured anymore.
//
// Nobody would update them, and their readers would go on trusting a CA after it was rotated out.
func staleMachineCAs(ctx context.Context, client clientgo.Interface, namespaces []string) ([]corev1.ConfigMap, error) {
	configMaps, err := client.CoreV1().ConfigMaps(metav1.NamespaceAll).List(ctx, metav1.ListOptions{
		LabelSelector: labels.SelectorFromSet(machineCALabels).String(),
	})
	if err != nil {
		return nil, fmt.Errorf("error listing ConfigMaps with the machine CA: %w", err)
	}

	return slices.DeleteFunc(configMaps.Items, func(configMap corev1.ConfigMap) bool {
		return configMap.Name != constants.KubernetesMachineCAConfigMapName || slices.Contains(namespaces, configMap.Namespace)
	}), nil
}

func deleteMachineCAs(ctx context.Context, logger *zap.Logger, client clientgo.Interface, configMaps []corev1.ConfigMap) error {
	for _, configMap := range configMaps {
		if err := client.CoreV1().ConfigMaps(configMap.Namespace).Delete(ctx, configMap.Name, metav1.DeleteOptions{
			Preconditions: metav1.NewUIDPreconditions(string(configMap.UID)),
		}); err != nil && !apierrors.IsNotFound(err) && !apierrors.IsConflict(err) {
			return fmt.Errorf("error deleting machine CA from namespace %q: %w", configMap.Namespace, err)
		}

		logger.Info("deleted machine CA", zap.String("namespace", configMap.Namespace))
	}

	return nil
}
