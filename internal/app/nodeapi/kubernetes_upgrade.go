// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package nodeapi

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/blang/semver/v4"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/siderolabs/go-kubernetes/kubernetes/ssa"
	"github.com/siderolabs/go-kubernetes/kubernetes/upgrade"
	"go.uber.org/zap"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/util/rand"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"k8s.io/client-go/kubernetes"

	"github.com/siderolabs/talos/pkg/cluster"
	k8sup "github.com/siderolabs/talos/pkg/cluster/kubernetes"
	"github.com/siderolabs/talos/pkg/machinery/config/encoder"
	"github.com/siderolabs/talos/pkg/machinery/constants"
)

const (
	// defaultKubernetesUpgradeTimeout bounds an upgrade whose spec sets no timeout, and
	// maxKubernetesUpgradeTimeout any upgrade.
	defaultKubernetesUpgradeTimeout = time.Hour
	maxKubernetesUpgradeTimeout     = 6 * time.Hour
	// defaultReconcileTimeout is how long the manifest sync waits for objects, as in talosctl.
	defaultReconcileTimeout = 5 * time.Minute
	// defaultKubernetesUpgradePrefix names an upgrade created without a name or generateName.
	defaultKubernetesUpgradePrefix = "kubernetes-upgrade-"
	// dryRunLogLines bounds the log lines a dry run keeps and returns in its status.
	dryRunLogLines = 200
	// recordFlushInterval is how often a run writes new log lines into its ConfigMap.
	recordFlushInterval = 5 * time.Second
	// runStopTimeout bounds how long a stopping nodeapi waits for its runs to write their result
	// and release the Lease; the nodeapi service gives it more time before it is killed.
	runStopTimeout = 30 * time.Second
)

// These bound the steps of a create request, so that it answers before kube-apiserver gives up
// on the aggregated request. Tests shorten them.
var (
	detectVersionTimeout = 15 * time.Second
	dryRunTimeout        = 30 * time.Second
)

var defaultInventoryPolicy = string(ssa.InventoryPolicyAdoptIfNoInventory)

// serveKubernetesUpgrade answers every request for kubernetesupgrades. They describe the cluster,
// not a node, and live in kube-system, so the control plane that receives a request answers it
// itself instead of asking the nodes.
func (s *Server) serveKubernetesUpgrade(w http.ResponseWriter, r *http.Request, c *caller, req *request) {
	ctx := r.Context()

	if err := s.requireControlPlane(ctx, req.kind); err != nil {
		s.writeError(w, err)

		return
	}

	switch {
	case req.subresource == subresourceLog:
		s.serveKubernetesUpgradeLog(w, r, req)
	case req.verb == verbList:
		s.serveKubernetesUpgradeList(w, r, req)
	case req.verb == verbGet:
		s.serveKubernetesUpgradeGet(w, r, req)
	case req.verb == verbCreate:
		s.serveKubernetesUpgradeCreate(w, r, c, req)
	case req.verb == verbDelete:
		s.serveKubernetesUpgradeDelete(w, r, c, req)
	}
}

// requireControlPlane refuses a request for kubernetesupgrades on a worker, which a node API
// client can send to any node directly.
func (s *Server) requireControlPlane(ctx context.Context, k *kind) error {
	controlPlane, err := s.local.isControlPlane(ctx)
	if err != nil {
		return fmt.Errorf("reading the machine type of the node: %w", err)
	}

	if controlPlane {
		return nil
	}

	node, err := s.local.nodeName(ctx)
	if err != nil {
		return err
	}

	return apierrors.NewBadRequest(fmt.Sprintf("node %s is a worker; %s are served by control plane nodes, "+
		"so send the request through the cluster API or to a control plane node", node, k.Plural))
}

func (s *Server) serveKubernetesUpgradeList(w http.ResponseWriter, r *http.Request, req *request) {
	ctx := r.Context()

	selector, err := labels.Parse(r.URL.Query().Get("labelSelector"))
	if err != nil {
		s.writeError(w, badRequest("the label selector is invalid: %s", err))

		return
	}

	records, _, err := s.readKubernetesUpgrades(ctx, s.bookkeeper(), req.kind, "")
	if err != nil {
		s.writeError(w, err)

		return
	}

	items := make([]object, 0, len(records))

	for _, rec := range records {
		obj, err := toObject(rec.upgrade)
		if err != nil {
			s.writeError(w, err)

			return
		}

		if selector.Matches(labels.Set(labelsOf(obj))) {
			items = append(items, obj)
		}
	}

	slices.SortFunc(items, func(a, b object) int { return strings.Compare(nameOf(a), nameOf(b)) })

	s.writeObjects(w, r, req.kind, items, true)
}

func (s *Server) serveKubernetesUpgradeGet(w http.ResponseWriter, r *http.Request, req *request) {
	records, _, err := s.readKubernetesUpgrades(r.Context(), s.bookkeeper(), req.kind, req.name)
	if err != nil {
		s.writeError(w, err)

		return
	}

	obj, err := toObject(records[0].upgrade)
	if err != nil {
		s.writeError(w, err)

		return
	}

	s.writeObjects(w, r, req.kind, []object{obj}, false)
}

// serveKubernetesUpgradeLog returns the log lines of an upgrade that its ConfigMap keeps.
func (s *Server) serveKubernetesUpgradeLog(w http.ResponseWriter, r *http.Request, req *request) {
	query := r.URL.Query()

	if query.Get("follow") == "true" {
		s.writeError(w, badRequest("the log of a Kubernetes upgrade cannot be followed; read it again to see new lines"))

		return
	}

	tailLines, err := parseTailLines(query.Get("tailLines"))
	if err != nil {
		s.writeError(w, err)

		return
	}

	records, _, err := s.readKubernetesUpgrades(r.Context(), s.bookkeeper(), req.kind, req.name)
	if err != nil {
		s.writeError(w, err)

		return
	}

	lines := records[0].log
	if tailLines >= 0 && tailLines < len(lines) {
		lines = lines[len(lines)-tailLines:]
	}

	streamCopy(w, strings.NewReader(joinLog(lines)))
}

// readKubernetesUpgrades reads one upgrade, or all when name is empty, and reports an upgrade
// whose run stopped without a result as Failed. It returns the Lease as well.
func (s *Server) readKubernetesUpgrades(ctx context.Context, books *bookkeeper, k *kind, name string) ([]*record, leaseState, error) {
	var (
		records []*record
		lease   leaseState
	)

	err := books.do(ctx, func(ctx context.Context, kube kubernetes.Interface) error {
		// The Lease is read before the records. A run writes its result into its record and only
		// then releases the Lease, so a reader that found the Lease no longer held by a run reads
		// the result in the record afterwards. Read in the other order, a record could say
		// Running, the run could finish in between, and the free Lease would make it look
		// interrupted.
		var err error

		lease, err = readLease(ctx, kube, s.leases, s.now())
		if err != nil {
			return err
		}

		if name == "" {
			records, err = listRecords(ctx, kube, s.logger)
		} else {
			var rec *record

			rec, err = getRecord(ctx, kube, k, name)
			records = []*record{rec}
		}

		return err
	})
	if err != nil {
		return nil, leaseState{}, err
	}

	for _, rec := range records {
		reconcileInterrupted(rec, lease)
	}

	return records, lease, nil
}

func (s *Server) serveKubernetesUpgradeCreate(w http.ResponseWriter, r *http.Request, c *caller, req *request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBodySize))
	if err != nil {
		s.writeError(w, badRequest("failed to read the request: %s", err))

		return
	}

	dryRun := r.URL.Query().Get("dryRun") == metav1.DryRunAll
	user := callerName(c.User, c.Roles)

	obj, err := s.createKubernetesUpgrade(r.Context(), req.kind, body, dryRun, user)
	if err != nil {
		s.logger.Info("action refused", zap.String("resource", req.kind.Plural), zap.String("user", user), zap.Error(err))
		s.writeError(w, err)

		return
	}

	s.logger.Info("action accepted",
		zap.String("resource", req.kind.Plural),
		zap.String("name", nameOf(obj)),
		zap.String("user", user),
		zap.Bool("dry_run", dryRun),
	)

	s.writeJSON(w, http.StatusCreated, obj)
}

// createKubernetesUpgrade checks a KubernetesUpgrade and the upgrade path, and then either runs
// the upgrade as a dry run or starts it in the background.
func (s *Server) createKubernetesUpgrade(ctx context.Context, k *kind, body []byte, dryRun bool, user string) (object, error) {
	var ku KubernetesUpgrade

	if err := decodeAction(k, body, &ku); err != nil {
		return nil, err
	}

	options, err := validateKubernetesUpgrade(k, &ku)
	if err != nil {
		return nil, err
	}

	node, err := s.local.nodeName(ctx)
	if err != nil {
		return nil, err
	}

	ku.Labels = map[string]string{NodeLabel: node}

	books := s.bookkeeper()

	var (
		lease leaseState
		nodes []corev1.Node
	)

	err = books.do(ctx, func(ctx context.Context, kube kubernetes.Interface) error {
		var readErr error

		if lease, readErr = readLease(ctx, kube, s.leases, s.now()); readErr != nil {
			return readErr
		}

		nodes, readErr = listNodes(ctx, kube)

		return readErr
	})
	if err != nil {
		return nil, err
	}

	if lease.active {
		return nil, errUpgradeRunning(k, ku.Name, lease.holder)
	}

	if err = s.checkControlPlanesServeKubernetesUpgrades(ctx, k, nodes, node); err != nil {
		return nil, err
	}

	upgrader, err := s.newUpgrader(ctx, ku.Spec.Endpoint)
	if err != nil {
		return nil, err
	}

	started := false

	defer func() {
		if !started {
			if closeErr := upgrader.Close(); closeErr != nil {
				s.logger.Debug("closing the clients of a Kubernetes upgrade", zap.Error(closeErr))
			}
		}
	}()

	if err = s.planKubernetesUpgrade(ctx, k, upgrader, nodes, &ku, &options); err != nil {
		return nil, err
	}

	if dryRun {
		return s.dryRunKubernetesUpgrade(ctx, upgrader, &ku, options)
	}

	if err = s.startKubernetesUpgrade(ctx, k, books, upgrader, &ku, options, user); err != nil {
		return nil, err
	}

	started = true

	return toObject(ku)
}

// validateKubernetesUpgrade checks the fields of a KubernetesUpgrade, fills in its name and its
// timeout, and returns the upgrade options it asks for, without the upgrade path.
//
//nolint:gocyclo,cyclop
func validateKubernetesUpgrade(k *kind, ku *KubernetesUpgrade) (k8sup.UpgradeOptions, error) {
	spec := &ku.Spec

	var errs field.ErrorList

	if ku.APIVersion != GroupVersion {
		errs = append(errs, field.Invalid(field.NewPath("apiVersion"), ku.APIVersion, "must be "+GroupVersion))
	}

	if ku.Kind != k.Kind {
		errs = append(errs, field.Invalid(field.NewPath("kind"), ku.Kind, "must be "+k.Kind))
	}

	errs = append(errs, nameKubernetesUpgrade(&ku.ObjectMeta)...)

	toPath := field.NewPath("spec", "toVersion")

	if spec.ToVersion == "" {
		errs = append(errs, field.Required(toPath, "name the Kubernetes version to upgrade to, such as "+constants.DefaultKubernetesVersion))
	} else {
		errs = append(errs, checkKubernetesVersion(toPath, spec.ToVersion)...)
	}

	if spec.FromVersion != "" {
		errs = append(errs, checkKubernetesVersion(field.NewPath("spec", "fromVersion"), spec.FromVersion)...)
	}

	if spec.Endpoint != "" {
		if err := cluster.ValidateKubernetesEndpoint(spec.Endpoint); err != nil {
			errs = append(errs, field.Invalid(field.NewPath("spec", "endpoint"), spec.Endpoint,
				"must be a Kubernetes API endpoint such as https://192.168.0.10:6443 or k8s.example.com"))
		}
	}

	if spec.Timeout == nil {
		spec.Timeout = &metav1.Duration{Duration: defaultKubernetesUpgradeTimeout}
	}

	timeout := spec.Timeout.Duration

	if timeout <= 0 || timeout > maxKubernetesUpgradeTimeout {
		errs = append(errs, field.Invalid(field.NewPath("spec", "timeout"), timeout.String(),
			fmt.Sprintf("must be a duration longer than zero and at most %s", maxKubernetesUpgradeTimeout)))
	}

	images := []struct {
		field    string
		value    *string
		fallback string
	}{
		{"kubeletImage", &spec.KubeletImage, constants.KubeletImage},
		{"apiServerImage", &spec.APIServerImage, constants.KubernetesAPIServerImage},
		{"controllerManagerImage", &spec.ControllerManagerImage, constants.KubernetesControllerManagerImage},
		{"schedulerImage", &spec.SchedulerImage, constants.KubernetesSchedulerImage},
		{"proxyImage", &spec.ProxyImage, constants.KubeProxyImage},
	}

	repositories := make([]string, len(images))

	for i, image := range images {
		repositories[i] = image.fallback

		if *image.value == "" {
			continue
		}

		if _, err := name.NewRepository(*image.value); err != nil {
			errs = append(errs, field.Invalid(field.NewPath("spec", image.field), *image.value,
				"must be an image repository without a tag, such as "+image.fallback+"; the tag v<toVersion> is added to it"))

			continue
		}

		repositories[i] = *image.value
	}

	policyName := spec.Manifests.InventoryPolicy
	if policyName == "" {
		policyName = defaultInventoryPolicy
	}

	policy, err := ssa.ParseInventoryPolicy(policyName)
	if err != nil {
		errs = append(errs, field.NotSupported(field.NewPath("spec", "manifests", "inventoryPolicy"), spec.Manifests.InventoryPolicy,
			[]string{string(ssa.InventoryPolicyMustMatch), string(ssa.InventoryPolicyAdoptIfNoInventory), string(ssa.InventoryPolicyAdoptAll)}))
	}

	reconcileTimeout := defaultReconcileTimeout

	if t := spec.Manifests.ReconcileTimeout; t != nil {
		reconcileTimeout = t.Duration

		if reconcileTimeout < 0 || reconcileTimeout >= timeout {
			errs = append(errs, field.Invalid(field.NewPath("spec", "manifests", "reconcileTimeout"), t.Duration.String(),
				fmt.Sprintf("must be zero, to skip the wait, or a duration shorter than spec.timeout, %s", timeout)))
		}
	}

	if len(errs) > 0 {
		return k8sup.UpgradeOptions{}, errInvalid(k, ku.Name, errs)
	}

	return k8sup.UpgradeOptions{
		PrePullImages:          spec.PrePullImages == nil || *spec.PrePullImages,
		UpgradeKubelet:         spec.UpgradeKubelet == nil || *spec.UpgradeKubelet,
		EncoderOpt:             encoder.WithComments(encoder.CommentsDisabled),
		KubeletImage:           repositories[0],
		APIServerImage:         repositories[1],
		ControllerManagerImage: repositories[2],
		SchedulerImage:         repositories[3],
		ProxyImage:             repositories[4],
		NoPrune:                spec.Manifests.NoPrune,
		ForceManifests:         spec.Manifests.Force,
		ReconcileTimeout:       reconcileTimeout,
		SkipManifestWait:       reconcileTimeout == 0,
		InventoryPolicy:        policy,
	}, nil
}

// nameKubernetesUpgrade fills in the name of an upgrade from generateName and checks that the
// name of its ConfigMap is valid.
func nameKubernetesUpgrade(om *metav1.ObjectMeta) field.ErrorList {
	if om.Name == "" {
		prefix := om.GenerateName
		if prefix == "" {
			prefix = defaultKubernetesUpgradePrefix
		}

		om.Name = prefix + rand.String(5)
	}

	om.GenerateName = ""
	om.CreationTimestamp = metav1.NewTime(time.Now().UTC().Truncate(time.Second))

	var errs field.ErrorList

	for _, problem := range validation.IsDNS1123Subdomain(recordName(om.Name)) {
		errs = append(errs, field.Invalid(field.NewPath("metadata", "name"), om.Name,
			fmt.Sprintf("must be a lowercase DNS name of at most %d characters: %s", validation.DNS1123SubdomainMaxLength-len(kubernetesUpgradeRecordPrefix), problem)))
	}

	return errs
}

// checkKubernetesVersion accepts a version such as 1.38.1 or v1.38.1.
func checkKubernetesVersion(path *field.Path, version string) field.ErrorList {
	if _, err := semver.Parse(strings.TrimPrefix(version, "v")); err != nil {
		return field.ErrorList{field.Invalid(path, version, "must be a Kubernetes version such as "+constants.DefaultKubernetesVersion)}
	}

	return nil
}

func listNodes(ctx context.Context, kube kubernetes.Interface) ([]corev1.Node, error) {
	nodes, err := kube.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, errUnavailable("listing the nodes of the cluster: %s", err)
	}

	return nodes.Items, nil
}

func isControlPlaneNode(node *corev1.Node) bool {
	_, ok := node.Labels[constants.LabelNodeRoleControlPlane]

	return ok
}

// checkControlPlanesServeKubernetesUpgrades refuses an upgrade while a control plane node runs
// an older nodeapi. Each control plane registers the RBAC roles of the group with the rules its
// own release knows, so an older one takes the rules for kubernetesupgrades away again every
// time it registers, and a node that does not serve the kind cannot answer for it.
func (s *Server) checkControlPlanesServeKubernetesUpgrades(ctx context.Context, k *kind, nodes []corev1.Node, local string) error {
	for i := range nodes {
		node := &nodes[i]

		if !isControlPlaneNode(node) || node.Name == local {
			continue
		}

		t := target{Name: node.Name}

		for _, addr := range node.Status.Addresses {
			if addr.Type == corev1.NodeInternalIP {
				t.Address = addr.Address

				break
			}
		}

		serves, err := s.peerServesKubernetesUpgrades(ctx, t)
		if err != nil {
			return errUnavailable("checking that control plane node %s serves %s failed: %s; "+
				"a Kubernetes upgrade starts only when every control plane node runs a release that serves it", node.Name, k.Plural, err)
		}

		if !serves {
			return apierrors.NewBadRequest(fmt.Sprintf("control plane node %s runs a release of HeimdallOS whose nodeapi does not serve %s; "+
				"upgrade every control plane node to the release of this node first, then create the KubernetesUpgrade again", node.Name, k.Plural))
		}
	}

	return nil
}

// planKubernetesUpgrade detects the version to upgrade from when the spec does not name it,
// checks the upgrade path, and writes the plan into the status: the versions, the nodes and
// the images.
func (s *Server) planKubernetesUpgrade(ctx context.Context, k *kind, upgrader kubernetesUpgrader, nodes []corev1.Node,
	ku *KubernetesUpgrade, options *k8sup.UpgradeOptions,
) error {
	from := ku.Spec.FromVersion

	if from == "" {
		detectCtx, cancel := context.WithTimeout(ctx, detectVersionTimeout)
		defer cancel()

		detected, err := upgrader.LowestVersion(detectCtx, io.Discard)
		if err != nil {
			return errUnavailable("%s; set spec.fromVersion to the version the cluster runs", err)
		}

		from = detected
	}

	path, err := upgrade.NewPath(from, ku.Spec.ToVersion)
	if err != nil {
		return errInvalid(k, ku.Name, field.ErrorList{field.Invalid(field.NewPath("spec", "fromVersion"), from, err.Error())})
	}

	if !path.IsSupported() {
		return errInvalid(k, ku.Name, field.ErrorList{field.Invalid(field.NewPath("spec", "toVersion"), ku.Spec.ToVersion,
			fmt.Sprintf("an upgrade from %s to %s is not supported; upgrade one minor version at a time", path.FromVersion(), path.ToVersion()))})
	}

	options.Path = path

	controlPlanes, workers := clusterNodeNames(nodes)

	status := &ku.Status
	status.FromVersion = path.FromVersion()
	status.ToVersion = path.ToVersion()
	status.ControlPlaneNodes = controlPlanes

	tag := ":v" + path.ToVersion()
	status.Images = &KubernetesUpgradeImages{
		APIServer:         options.APIServerImage + tag,
		ControllerManager: options.ControllerManagerImage + tag,
		Scheduler:         options.SchedulerImage + tag,
		Proxy:             options.ProxyImage + tag,
	}

	if options.UpgradeKubelet {
		status.WorkerNodes = workers
		status.Images.Kubelet = options.KubeletImage + tag
	}

	return nil
}

// clusterNodeNames returns the names of the control plane nodes and of the workers.
func clusterNodeNames(nodes []corev1.Node) (controlPlanes, workers []string) {
	for i := range nodes {
		if isControlPlaneNode(&nodes[i]) {
			controlPlanes = append(controlPlanes, nodes[i].Name)
		} else {
			workers = append(workers, nodes[i].Name)
		}
	}

	slices.Sort(controlPlanes)
	slices.Sort(workers)

	return controlPlanes, workers
}

// dryRunStep is a check of a dry run, found by the line pkg/cluster/kubernetes logs when the
// check starts.
type dryRunStep struct {
	marker      string
	description string
	// kubelet steps run only when the upgrade includes the kubelets.
	kubelet bool
}

var dryRunSteps = []dryRunStep{
	{marker: "discovered controlplane nodes", description: "finding the nodes"},
	{marker: "checking for removed Kubernetes component flags", description: "the check for removed component flags"},
	{marker: "checking for removed Kubernetes API resource versions", description: "the check for removed API versions"},
	{marker: `updating "kube-apiserver"`, description: "the kube-apiserver plan"},
	{marker: `updating "kube-controller-manager"`, description: "the kube-controller-manager plan"},
	{marker: `updating "kube-scheduler"`, description: "the kube-scheduler plan"},
	{marker: "updating kube-proxy", description: "the kube-proxy plan"},
	{marker: "updating kubelet", description: "the kubelet plan", kubelet: true},
	{marker: "updating manifests", description: "the diff of the bootstrap manifests"},
}

// skippedDryRunSteps returns the checks of a dry run that did not start, judged by the lines it
// logged: every check after the last one that started.
func skippedDryRunSteps(lines []string, kubelet bool) []string {
	reached := -1

	for i, step := range dryRunSteps {
		for _, line := range lines {
			if strings.Contains(line, step.marker) {
				reached = i

				break
			}
		}
	}

	var skipped []string

	for _, step := range dryRunSteps[reached+1:] {
		if step.kubelet && !kubelet {
			continue
		}

		skipped = append(skipped, step.description)
	}

	return skipped
}

// dryRunKubernetesUpgrade runs the upgrade with DryRun set, which reads every node and diffs the
// manifests without changing anything. Pre-pulling images is turned off, because a pull changes
// the nodes. A dry run that does not finish in time returns the plan, the lines it logged and
// the phase DryRunIncomplete, naming the checks it skipped.
func (s *Server) dryRunKubernetesUpgrade(ctx context.Context, upgrader kubernetesUpgrader, ku *KubernetesUpgrade,
	options k8sup.UpgradeOptions,
) (object, error) {
	log := newLineLog(dryRunLogLines)

	options.DryRun = true
	options.PrePullImages = false
	options.LogOutput = log

	runCtx, cancel := context.WithTimeout(ctx, dryRunTimeout)
	defer cancel()

	err := upgrader.Upgrade(runCtx, options)

	status := &ku.Status
	status.Log = log.lines()

	switch {
	case err == nil:
		status.Phase = PhaseDryRun
		status.Message = fmt.Sprintf("the upgrade from Kubernetes %s to %s passed the dry run; nothing was changed", status.FromVersion, status.ToVersion)
	case errors.Is(runCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil:
		status.Phase = PhaseDryRunIncomplete
		status.Message = fmt.Sprintf("the dry run of the upgrade from Kubernetes %s to %s did not finish within %s, so these checks did not run: %s; "+
			"status.log shows how far the checks got, and nothing was changed", status.FromVersion, status.ToVersion, dryRunTimeout,
			strings.Join(skippedDryRunSteps(status.Log, options.UpgradeKubelet), ", "))
	default:
		return nil, apierrors.NewBadRequest(fmt.Sprintf("the dry run of the upgrade from Kubernetes %s to %s failed: %s; nothing was changed",
			status.FromVersion, status.ToVersion, err))
	}

	return toObject(ku)
}

// startKubernetesUpgrade takes the Lease, saves the upgrade in its ConfigMap and starts the run
// in the background.
func (s *Server) startKubernetesUpgrade(ctx context.Context, k *kind, books *bookkeeper, upgrader kubernetesUpgrader,
	ku *KubernetesUpgrade, options k8sup.UpgradeOptions, user string,
) error {
	if err := context.Cause(s.runsCtx); err != nil {
		return errUnavailable("nodeapi on this node is stopping, so it does not start a Kubernetes upgrade; send the request again")
	}

	now := s.now()

	err := books.do(ctx, func(ctx context.Context, kube kubernetes.Interface) error {
		return acquireLease(ctx, kube, s.leases, k, ku.Name, now, s.leaseTiming, func(ctx context.Context, kube kubernetes.Interface, previous leaseState) error {
			return recordEndedUpgrades(ctx, kube, ku.Name, previous, now)
		})
	})
	if err != nil {
		return err
	}

	node := ku.Labels[NodeLabel]
	started := metav1.NewTime(now.UTC().Truncate(time.Second))

	ku.Status.Phase = PhaseAccepted
	ku.Status.StartTime = &started
	ku.Status.Message = fmt.Sprintf("control plane node %s is upgrading Kubernetes from %s to %s; "+
		"follow it with kubectl get kubernetesupgrade %s", node, ku.Status.FromVersion, ku.Status.ToVersion, ku.Name)

	run := s.newKubernetesUpgradeRun(ku, now)

	err = books.do(ctx, func(ctx context.Context, kube kubernetes.Interface) error {
		return createRecord(ctx, kube, k, &run.record)
	})
	if err != nil {
		run.cancel(nil)

		// the request may have ended, which is no reason to keep the lock until it expires
		releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), releaseTimeout)
		defer cancel()

		if releaseErr := run.release(releaseCtx, nil); releaseErr != nil {
			s.logger.Warn("releasing the Lease of a Kubernetes upgrade which could not be saved", zap.String("name", ku.Name), zap.Error(releaseErr))
		}

		return err
	}

	ku.UID = run.record.upgrade.UID

	if err = books.do(ctx, func(ctx context.Context, kube kubernetes.Interface) error { return pruneRecords(ctx, kube, s.logger) }); err != nil {
		s.logger.Warn("deleting old Kubernetes upgrade records failed; they are deleted when the next upgrade starts", zap.Error(err))
	}

	run.logger.Info("Kubernetes upgrade accepted",
		zap.String("from", ku.Status.FromVersion), zap.String("to", ku.Status.ToVersion), zap.String("user", user))

	options.LogOutput = run

	s.startRun(run, upgrader, options)

	return nil
}

// recordEndedUpgrades writes the result of the upgrades whose runs ended without writing it: the
// one whose Lease expired, and the one whose result the Lease kept. It runs before the Lease is
// taken, which clears both, so a failure refuses the new upgrade rather than lose the result.
func recordEndedUpgrades(ctx context.Context, kube kubernetes.Interface, name string, previous leaseState, now time.Time) error {
	var ended []string

	if previous.holder != "" && previous.holder != name {
		ended = append(ended, previous.holder)
	}

	if previous.lease != nil {
		if kept := previous.lease.Annotations[annotationResultOf]; kept != "" && !slices.Contains(ended, kept) {
			ended = append(ended, kept)
		}
	}

	for _, upgrade := range ended {
		if err := markInterrupted(ctx, kube, upgrade, previous, now); err != nil {
			return errUnavailable("writing the result of the ended Kubernetes upgrade %s into ConfigMap %s/%s failed, "+
				"so the new upgrade did not start; send the request again: %s", upgrade, ServiceNamespace, recordName(upgrade), err)
		}
	}

	return nil
}

func (s *Server) newKubernetesUpgradeRun(ku *KubernetesUpgrade, acquired time.Time) *kubernetesUpgradeRun {
	timeout := ku.Spec.Timeout.Duration

	ctx, cancel := context.WithCancelCause(s.runsCtx)
	ctx, cancelTimeout := context.WithTimeoutCause(ctx, timeout, errRunTimedOut(timeout))

	return &kubernetesUpgradeRun{
		books:    s.bookkeeper(),
		logger:   s.logger.With(zap.String("kubernetes_upgrade", ku.Name)),
		timing:   s.leaseTiming,
		ctx:      ctx,
		acquired: acquired,
		cancel: func(cause error) {
			cancel(cause)
			cancelTimeout()
		},
		record: record{upgrade: *ku},
	}
}

// startRun runs an upgrade in the background and keeps it in the runs of the server until it
// ends, so that a delete request can cancel it and a stopping nodeapi can wait for it.
func (s *Server) startRun(run *kubernetesUpgradeRun, upgrader kubernetesUpgrader, options k8sup.UpgradeOptions) {
	name := run.name()

	s.runsMu.Lock()
	s.runs[name] = run
	s.runsWG.Add(1)
	s.runsMu.Unlock()

	go func() {
		defer s.runsWG.Done()

		run.execute(upgrader, options)

		s.runsMu.Lock()
		delete(s.runs, name)
		s.runsMu.Unlock()
	}()
}

func (s *Server) localRun(name string) *kubernetesUpgradeRun {
	s.runsMu.Lock()
	defer s.runsMu.Unlock()

	return s.runs[name]
}

// stopKubernetesUpgrades stops the runs of this node and waits, at most timeout, until they
// wrote their result and released the Lease.
func (s *Server) stopKubernetesUpgrades(timeout time.Duration) {
	s.stopRuns(errNodeAPIStopped)

	done := make(chan struct{})

	go func() {
		s.runsWG.Wait()
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(timeout):
		s.logger.Warn("a Kubernetes upgrade did not write its result in time before nodeapi stopped; its lock expires on its own",
			zap.Duration("waited", timeout))
	}
}

// serveKubernetesUpgradeDelete cancels a running upgrade, or deletes the record of one that ended.
func (s *Server) serveKubernetesUpgradeDelete(w http.ResponseWriter, r *http.Request, c *caller, req *request) {
	ctx := r.Context()
	user := callerName(c.User, c.Roles)
	books := s.bookkeeper()

	records, _, err := s.readKubernetesUpgrades(ctx, books, req.kind, req.name)
	if err != nil {
		s.writeError(w, err)

		return
	}

	rec := records[0]

	if inProgress(rec.upgrade.Status.Phase) {
		s.cancelKubernetesUpgrade(w, r, books, req, rec, user)

		return
	}

	if err = books.do(ctx, func(ctx context.Context, kube kubernetes.Interface) error { return deleteRecord(ctx, kube, req.name) }); err != nil {
		s.writeError(w, errUnavailable("deleting Kubernetes upgrade %s: %s", req.name, err))

		return
	}

	s.logger.Info("action accepted", zap.String("resource", req.kind.Plural), zap.String("name", req.name),
		zap.String("user", user), zap.String("action", "delete"))

	s.writeJSON(w, http.StatusOK, &metav1.Status{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Status"},
		Status:   metav1.StatusSuccess,
		Details:  &metav1.StatusDetails{Name: req.name, Group: Group, Kind: req.kind.Plural, UID: rec.upgrade.UID},
	})
}

// cancelKubernetesUpgrade asks the run of an upgrade to stop: at once when it runs on this
// node, and otherwise through the Lease, which the run reads every time it renews it.
func (s *Server) cancelKubernetesUpgrade(w http.ResponseWriter, r *http.Request, books *bookkeeper, req *request, rec *record, user string) {
	node := rec.upgrade.Labels[NodeLabel]

	if run := s.localRun(req.name); run != nil {
		run.cancel(canceledError{user: user})
	} else {
		err := books.do(r.Context(), func(ctx context.Context, kube kubernetes.Interface) error {
			return requestCancel(ctx, kube, req.name, user)
		})

		switch {
		case errors.Is(err, errNotRunning):
			s.writeError(w, apierrors.NewConflict(groupResource(req.kind), req.name,
				errors.New("the upgrade ended while it was being canceled; delete it again to delete its record")))

			return
		case err != nil:
			s.writeError(w, errUnavailable("asking Kubernetes upgrade %s to stop failed: %s; delete it again", req.name, err))

			return
		}
	}

	s.logger.Info("action accepted", zap.String("resource", req.kind.Plural), zap.String("name", req.name),
		zap.String("user", user), zap.String("action", "cancel"))

	// The details carry no UID: kubectl delete then sees the object that stays, now Failed, as a
	// different one and does not wait for it to disappear, which it would do with a watch this
	// API does not serve.
	s.writeJSON(w, http.StatusAccepted, &metav1.Status{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Status"},
		Status:   metav1.StatusSuccess,
		Code:     http.StatusAccepted,
		Message: fmt.Sprintf("Kubernetes upgrade %s is being canceled: control plane node %s stops it within %s, "+
			"and kubectl get kubernetesupgrade %s then shows it as Failed; delete it again to delete its record", req.name, node,
			s.leaseTiming.renewInterval, req.name),
		Details: &metav1.StatusDetails{Name: req.name, Group: Group, Kind: req.kind.Plural},
	})
}
