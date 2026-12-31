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
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/util/rand"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"k8s.io/client-go/kubernetes"

	k8sup "github.com/siderolabs/talos/pkg/cluster/kubernetes"
	"github.com/siderolabs/talos/pkg/machinery/config/encoder"
	"github.com/siderolabs/talos/pkg/machinery/constants"
)

const (
	// kubernetesUpgradeRunTime bounds a whole upgrade once it is accepted.
	kubernetesUpgradeRunTime = time.Hour
	// defaultReconcileTimeout is how long the manifest sync waits for objects, as in talosctl.
	defaultReconcileTimeout = 5 * time.Minute
	// defaultKubernetesUpgradePrefix names an upgrade created without a name or generateName.
	defaultKubernetesUpgradePrefix = "kubernetes-upgrade-"
	// dryRunLogLines bounds the log lines a dry run returns in its status.
	dryRunLogLines = 200
	// recordFlushInterval is how often a run writes new log lines into its ConfigMap.
	recordFlushInterval = 5 * time.Second
	// recordWriteTimeout bounds one attempt to write the record or the Lease.
	recordWriteTimeout = 20 * time.Second
	// finalWriteTimeout bounds the writes at the end of a run, which retry while
	// kube-apiserver restarts.
	finalWriteTimeout = 2 * time.Minute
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

	records, err := s.readKubernetesUpgrades(ctx, req.kind, "")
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
	records, err := s.readKubernetesUpgrades(r.Context(), req.kind, req.name)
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

	records, err := s.readKubernetesUpgrades(r.Context(), req.kind, req.name)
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
// whose run stopped without a result as Failed.
func (s *Server) readKubernetesUpgrades(ctx context.Context, k *kind, name string) ([]*record, error) {
	kube, err := s.upgradeKube(ctx)
	if err != nil {
		return nil, err
	}

	var records []*record

	if name == "" {
		records, err = listRecords(ctx, kube)
	} else {
		var rec *record

		rec, err = getRecord(ctx, kube, k, name)
		records = []*record{rec}
	}

	if err != nil {
		return nil, err
	}

	lease, err := readLease(ctx, kube, time.Now())
	if err != nil {
		return nil, err
	}

	for _, rec := range records {
		reconcileInterrupted(rec, lease)
	}

	return records, nil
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

	kube, err := s.upgradeKube(ctx)
	if err != nil {
		return nil, err
	}

	lease, err := readLease(ctx, kube, time.Now())
	if err != nil {
		return nil, err
	}

	if lease.active {
		return nil, errUpgradeRunning(k, ku.Name, lease.holder)
	}

	upgrader, err := s.newUpgrader(ctx)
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

	if err = s.planKubernetesUpgrade(ctx, k, kube, upgrader, &ku, &options); err != nil {
		return nil, err
	}

	if dryRun {
		return s.dryRunKubernetesUpgrade(ctx, upgrader, &ku, options)
	}

	if err = s.startKubernetesUpgrade(ctx, k, kube, upgrader, &ku, options, user); err != nil {
		return nil, err
	}

	started = true

	return toObject(ku)
}

// validateKubernetesUpgrade checks the fields of a KubernetesUpgrade, fills in its name, and
// returns the upgrade options it asks for, without the upgrade path.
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

		if reconcileTimeout < 0 || reconcileTimeout >= kubernetesUpgradeRunTime {
			errs = append(errs, field.Invalid(field.NewPath("spec", "manifests", "reconcileTimeout"), t.Duration.String(),
				fmt.Sprintf("must be zero, to skip the wait, or a duration shorter than %s, the time an upgrade may take", kubernetesUpgradeRunTime)))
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

// planKubernetesUpgrade detects the version to upgrade from when the spec does not name it,
// checks the upgrade path, and writes the plan into the status: the versions, the nodes and
// the images.
func (s *Server) planKubernetesUpgrade(ctx context.Context, k *kind, kube kubernetes.Interface, upgrader kubernetesUpgrader,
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

	controlPlanes, workers, err := clusterNodeNames(ctx, kube)
	if err != nil {
		return err
	}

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
func clusterNodeNames(ctx context.Context, kube kubernetes.Interface) (controlPlanes, workers []string, err error) {
	nodes, err := kube.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, nil, errUnavailable("listing the nodes of the cluster: %s", err)
	}

	for _, node := range nodes.Items {
		if _, ok := node.Labels[constants.LabelNodeRoleControlPlane]; ok {
			controlPlanes = append(controlPlanes, node.Name)
		} else {
			workers = append(workers, node.Name)
		}
	}

	slices.Sort(controlPlanes)
	slices.Sort(workers)

	return controlPlanes, workers, nil
}

// dryRunKubernetesUpgrade runs the upgrade with DryRun set, which reads every node and diffs the
// manifests without changing anything. Pre-pulling images is turned off, because a pull changes
// the nodes. A dry run that does not finish in time returns the plan and the lines it logged.
func (s *Server) dryRunKubernetesUpgrade(ctx context.Context, upgrader kubernetesUpgrader, ku *KubernetesUpgrade,
	options k8sup.UpgradeOptions,
) (object, error) {
	log := &lineLog{}

	options.DryRun = true
	options.PrePullImages = false
	options.LogOutput = log

	runCtx, cancel := context.WithTimeout(ctx, dryRunTimeout)
	defer cancel()

	err := upgrader.Upgrade(runCtx, options)

	status := &ku.Status
	status.Phase = PhaseDryRun
	status.Log = log.tail(dryRunLogLines)

	switch {
	case err == nil:
		status.Message = fmt.Sprintf("the upgrade from Kubernetes %s to %s passed the dry run; nothing was changed", status.FromVersion, status.ToVersion)
	case errors.Is(runCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil:
		status.Message = fmt.Sprintf("the dry run of the upgrade from Kubernetes %s to %s did not finish within %s; "+
			"status shows the plan and status.log how far the checks got, and nothing was changed", status.FromVersion, status.ToVersion, dryRunTimeout)
	default:
		return nil, apierrors.NewBadRequest(fmt.Sprintf("the dry run of the upgrade from Kubernetes %s to %s failed: %s; nothing was changed",
			status.FromVersion, status.ToVersion, err))
	}

	return toObject(ku)
}

// startKubernetesUpgrade takes the Lease, saves the upgrade in its ConfigMap and starts the run
// in the background.
func (s *Server) startKubernetesUpgrade(ctx context.Context, k *kind, kube kubernetes.Interface, upgrader kubernetesUpgrader,
	ku *KubernetesUpgrade, options k8sup.UpgradeOptions, user string,
) error {
	now := time.Now()

	interrupted, err := acquireLease(ctx, kube, k, ku.Name, now)
	if err != nil {
		return err
	}

	if interrupted != "" {
		if err = markInterrupted(ctx, kube, interrupted, now); err != nil {
			s.logger.Warn("recording an interrupted Kubernetes upgrade", zap.String("name", interrupted), zap.Error(err))
		}
	}

	node := ku.Labels[NodeLabel]
	started := metav1.NewTime(now.UTC().Truncate(time.Second))

	ku.Status.Phase = PhaseAccepted
	ku.Status.StartTime = &started
	ku.Status.Message = fmt.Sprintf("control plane node %s is upgrading Kubernetes from %s to %s; "+
		"follow it with kubectl get kubernetesupgrade %s", node, ku.Status.FromVersion, ku.Status.ToVersion, ku.Name)

	run := &kubernetesUpgradeRun{
		kube:   s.upgradeKube,
		logger: s.logger.With(zap.String("kubernetes_upgrade", ku.Name)),
		record: record{upgrade: *ku},
	}

	if err = createRecord(ctx, kube, k, &run.record); err != nil {
		if releaseErr := releaseLease(ctx, kube, ku.Name); releaseErr != nil {
			s.logger.Warn("releasing the Lease of a Kubernetes upgrade which could not be saved", zap.String("name", ku.Name), zap.Error(releaseErr))
		}

		return err
	}

	run.logger.Info("Kubernetes upgrade accepted",
		zap.String("from", ku.Status.FromVersion), zap.String("to", ku.Status.ToVersion), zap.String("user", user))

	options.LogOutput = run

	go run.execute(upgrader, options)

	return nil
}
