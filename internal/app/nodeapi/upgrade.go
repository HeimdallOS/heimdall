// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package nodeapi

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/go-containerregistry/pkg/name"
	"go.uber.org/zap"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/util/validation/field"

	"github.com/siderolabs/talos/cmd/talosctl/pkg/talos/destructive"
	machineapi "github.com/siderolabs/talos/pkg/machinery/api/machine"
	"github.com/siderolabs/talos/pkg/machinery/config/machine"
	"github.com/siderolabs/talos/pkg/machinery/version"
)

var upgradeRebootModes = map[string]machineapi.UpgradeRequest_RebootMode{
	"":           machineapi.UpgradeRequest_DEFAULT,
	"default":    machineapi.UpgradeRequest_DEFAULT,
	"powercycle": machineapi.UpgradeRequest_POWERCYCLE,
}

// upgradeAnswerTimeout bounds how long a create request waits for machined to pull and check the
// installer image. It stays below forwardTimeout, so that the control plane which forwarded the
// request still gets the answer; a pull that takes longer goes on after the request returns.
var upgradeAnswerTimeout = 12 * time.Second

// upgradeRun is how long machined may take to pull and check the installer image once the
// request has returned.
const upgradeRun = 30 * time.Minute

// createUpgrade checks an Upgrade and, unless it is a dry run, asks machined to install the image
// and reboot, as talosctl upgrade does through the node API.
func (l *local) createUpgrade(ctx context.Context, k *kind, body []byte, dryRun bool) (object, error) {
	var upgrade Upgrade

	if err := decodeAction(k, body, &upgrade); err != nil {
		return nil, err
	}

	req, err := validateUpgrade(k, &upgrade)
	if err != nil {
		return nil, err
	}

	spec := upgrade.Spec

	if err := l.checkTarget(ctx, k, upgrade.Name, spec.NodeName); err != nil {
		return nil, err
	}

	if err := l.checkUpgradeQuorum(ctx, k, &upgrade); err != nil {
		return nil, err
	}
	release, fenceErr := l.acquireUpgradeFence(ctx, k, &upgrade)
	if fenceErr != nil {
		return nil, fenceErr
	}
	defer func() {
		ctx2, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		release(ctx2)
	}()

	upgrade.Labels = map[string]string{NodeLabel: spec.NodeName}
	upgrade.Status.FromVersion = version.Tag

	if dryRun {
		upgrade.Status.Phase = PhaseDryRun
		upgrade.Status.Message = fmt.Sprintf("node %s would install %s; the image has not been pulled", spec.NodeName, spec.Image)

		return toObject(upgrade)
	}

	actorID, pending, err := l.startUpgrade(req)
	if err != nil {
		return nil, apierrors.NewBadRequest(fmt.Sprintf("node %s refused the upgrade to %s: %s", spec.NodeName, spec.Image, err))
	}

	upgrade.Status.Phase = PhaseAccepted
	upgrade.Status.ActorID = actorID

	switch {
	case pending:
		upgrade.Status.Message = fmt.Sprintf("node %s is still pulling %s; it installs the image and reboots when the pull completes, "+
			"and a failed pull is written to the log of the nodeapi service", spec.NodeName, spec.Image)
	case spec.Stage:
		upgrade.Status.Message = fmt.Sprintf("node %s installs %s at its next reboot", spec.NodeName, spec.Image)
	default:
		upgrade.Status.Message = fmt.Sprintf("node %s is installing %s and will reboot into it", spec.NodeName, spec.Image)
	}

	return toObject(upgrade)
}

// startUpgrade passes the request to machined and waits for its answer for upgradeAnswerTimeout.
// machined pulls the installer image before it answers, which can take longer than a request
// may; then the upgrade goes on in the background and pending is true.
func (l *local) startUpgrade(req *machineapi.UpgradeRequest) (actorID string, pending bool, err error) {
	type answer struct {
		actorID string
		err     error
	}

	answers := make(chan answer, 1)

	go func() {
		// the upgrade must not stop when the client disconnects or the request times out
		ctx, cancel := context.WithTimeout(context.Background(), upgradeRun)
		defer cancel()

		id, err := l.machine.Upgrade(ctx, req)
		answers <- answer{id, err}
	}()

	timer := time.NewTimer(upgradeAnswerTimeout)
	defer timer.Stop()

	select {
	case a := <-answers:
		return a.actorID, false, a.err
	case <-timer.C:
		go func() {
			if a := <-answers; a.err != nil {
				l.logger.Warn("upgrade failed after its request returned", zap.String("image", req.GetImage()), zap.Error(a.err))
			}
		}()

		return "", true, nil
	}
}

// validateUpgrade checks the fields of an Upgrade and builds the request for machined.
func validateUpgrade(k *kind, upgrade *Upgrade) (*machineapi.UpgradeRequest, error) {
	spec := upgrade.Spec

	errs := checkActionMeta(k, upgrade.TypeMeta, &upgrade.ObjectMeta, spec.NodeName)

	imagePath := field.NewPath("spec", "image")

	switch {
	case spec.Image == "":
		errs = append(errs, field.Required(imagePath, "name the installer image, such as ghcr.io/heimdallos/installer:"+version.Tag))
	case strings.Contains(spec.Image, "://"):
		errs = append(errs, field.Invalid(imagePath, spec.Image, "name an image reference without a URL scheme"))
	default:
		if _, err := name.ParseReference(spec.Image); err != nil {
			errs = append(errs, field.Invalid(imagePath, spec.Image, "must be an OCI image reference: "+err.Error()))
		}
	}

	mode, ok := upgradeRebootModes[spec.RebootMode]
	if !ok {
		errs = append(errs, field.NotSupported(field.NewPath("spec", "rebootMode"), spec.RebootMode, []string{"default", "powercycle"}))
	}

	if len(errs) > 0 {
		return nil, errInvalid(k, upgrade.Name, errs)
	}

	return &machineapi.UpgradeRequest{
		Image: spec.Image,
		// the installer keeps the data on an upgrade whatever this says; preserve also
		// skips the etcd check of machined, which checkUpgradeQuorum replaces
		Preserve:   true,
		Stage:      spec.Stage,
		Force:      spec.AllowQuorumLoss,
		RebootMode: mode,
	}, nil
}

// checkUpgradeQuorum refuses to upgrade a control plane node when etcd would lose quorum while
// the node reboots: the node's own member is down for the reboot, and members that already do
// not answer do not count either. A single-member etcd is down during any upgrade of its node,
// as with talosctl, so it is not refused.
func (l *local) checkUpgradeQuorum(ctx context.Context, k *kind, upgrade *Upgrade) error {
	spec := upgrade.Spec

	facts := destructive.CollectNodeFacts(ctx, spec.NodeName, factsClient{l})

	// a node whose type cannot be read may run an etcd member, so only a known worker is skipped
	if facts.MachineType == machine.TypeWorker {
		return nil
	}

	impact := destructive.AssessEtcd([]destructive.NodeFacts{facts})

	refusal := upgradeRefusal(impact, facts)
	if refusal == "" || spec.AllowQuorumLoss {
		return nil
	}

	return errInvalid(k, upgrade.Name, field.ErrorList{
		field.Forbidden(field.NewPath("spec", "allowQuorumLoss"),
			fmt.Sprintf("%s; set spec.allowQuorumLoss to true to upgrade node %s anyway", refusal, spec.NodeName)),
	})
}

// upgradeRefusal says why rebooting the node into the new version would leave etcd without
// quorum, or returns an empty string when it would not.
func upgradeRefusal(e destructive.EtcdImpact, facts destructive.NodeFacts) string {
	if !e.Known {
		return fmt.Sprintf("refusing to upgrade: the etcd member list cannot be read (%s), so the effect on quorum is unknown",
			strings.Join(facts.Problems, "; "))
	}

	if len(e.Targeted) == 0 || e.Members <= 1 {
		return ""
	}

	if remaining := e.Remaining(); remaining < e.Quorum() {
		down := ""
		if len(e.Down) > 0 {
			down = fmt.Sprintf(" (%s already not answering)", strings.Join(e.Down, ", "))
		}

		return fmt.Sprintf("refusing to upgrade: while the node reboots, etcd would keep %d of %d members%s, "+
			"but it needs %d to keep quorum, so the cluster would stop accepting changes",
			remaining, e.Members, down, e.Quorum())
	}

	return ""
}
