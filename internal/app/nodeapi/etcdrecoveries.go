// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package nodeapi

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/cosi-project/runtime/pkg/safe"
	"github.com/cosi-project/runtime/pkg/state"
	"go.uber.org/zap"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation/field"

	"github.com/siderolabs/talos/pkg/machinery/resources/etcd"
)

// errDirectOnly refuses a recovery which came through kube-apiserver. kube-apiserver cannot work
// without etcd, so the cluster still has its etcd, and a recovery would start a second one.
func errDirectOnly(k *kind) error {
	return badRequest("%s go to the node directly: this request came through kube-apiserver, so etcd is running, and a recovery would start a second etcd cluster", k.Plural)
}

// serveSnapshotUpload passes the etcd snapshot in the body of a request on to machined, which
// keeps it for an EtcdRecovery.
//
// A snapshot is larger than the objects of this API, so it is never held in memory as a whole. The
// upload has no time limit of its own, because it depends on the size and the connection of the
// client, and it ends when the client goes away.
func (s *Server) serveSnapshotUpload(w http.ResponseWriter, r *http.Request, c *caller, req *request) {
	logger := s.logger.With(zap.String("resource", req.kind.Plural), zap.String("user", callerName(c.User, c.Roles)))

	size, err := s.local.uploadSnapshot(r, req)
	if err != nil {
		logger.Info("etcd snapshot refused", zap.Error(err))
		s.writeError(w, err)

		return
	}

	logger.Info("etcd snapshot stored", zap.Int64("bytes", size))

	s.writeJSON(w, http.StatusCreated, &metav1.Status{
		APIVersion: "v1", Kind: "Status",
		Status:  metav1.StatusSuccess,
		Code:    http.StatusCreated,
		Message: fmt.Sprintf("node %s stored the etcd snapshot of %d bytes; create an EtcdRecovery to start etcd from it", req.name, size),
	})
}

// uploadSnapshot checks an upload and sends its body to machined. It returns the size.
func (l *local) uploadSnapshot(r *http.Request, req *request) (int64, error) {
	ctx := r.Context()

	node, err := l.nodeName(ctx)
	if err != nil {
		return 0, err
	}

	if req.name != node {
		return 0, badRequest("this request reached node %q; send the snapshot for node %q to that node", node, req.name)
	}

	if r.URL.Query().Has("dryRun") {
		return 0, badRequest("the upload of a snapshot has no dry run; an EtcdRecovery has one")
	}

	snapshot := bufio.NewReaderSize(r.Body, uploadChunkSize)

	// an empty upload would replace the snapshot which is already on the node
	if _, err := snapshot.Peek(1); err != nil {
		if errors.Is(err, io.EOF) {
			return 0, badRequest("the request has no snapshot in its body")
		}

		return 0, badRequest("failed to read the snapshot: %s", err)
	}

	size, err := l.machine.UploadEtcdSnapshot(ctx, snapshot)
	if err != nil {
		return 0, badRequest("node %s did not store the etcd snapshot: %s", node, err)
	}

	return size, nil
}

// createEtcdRecovery checks an EtcdRecovery and, unless it is a dry run, starts etcd on this node
// from the uploaded snapshot.
func (l *local) createEtcdRecovery(ctx context.Context, k *kind, body []byte, dryRun bool) (object, error) {
	var recovery EtcdRecovery

	if err := decodeAction(k, body, &recovery); err != nil {
		return nil, err
	}

	if err := l.validateEtcdRecovery(ctx, k, &recovery); err != nil {
		return nil, err
	}

	node := recovery.Spec.NodeName
	recovery.Labels = map[string]string{NodeLabel: node}

	if dryRun {
		recovery.Status = ActionStatus{Phase: PhaseDryRun, Message: fmt.Sprintf("node %s would start etcd from the uploaded snapshot", node)}

		return toObject(recovery)
	}

	if err := l.machine.RecoverEtcd(ctx, recovery.Spec.SkipHashCheck); err != nil {
		return nil, apierrors.NewBadRequest(fmt.Sprintf("node %s refused the recovery: %s", node, err))
	}

	recovery.Status = ActionStatus{
		Phase:   PhaseAccepted,
		Message: fmt.Sprintf("node %s is starting etcd from the uploaded snapshot; kubectl get etcdmembershipstatuses shows how it goes", node),
	}

	return toObject(recovery)
}

// validateEtcdRecovery checks the fields of an EtcdRecovery, that it targets this node and names
// its hostname as confirmation, and that etcd can be recovered here.
func (l *local) validateEtcdRecovery(ctx context.Context, k *kind, recovery *EtcdRecovery) error {
	spec := recovery.Spec

	if errs := checkActionMeta(k, recovery.TypeMeta, &recovery.ObjectMeta, spec.NodeName); len(errs) > 0 {
		return errInvalid(k, recovery.Name, errs)
	}

	if err := l.checkTarget(ctx, k, recovery.Name, spec.NodeName); err != nil {
		return err
	}

	hostname, err := l.hostname(ctx)
	if err != nil {
		return err
	}

	if err := checkConfirmation(k, recovery.Name, spec.ConfirmNodeName, hostname, "the recovery starts a new etcd cluster on that node"); err != nil {
		return err
	}

	return l.checkEtcdHasNoData(ctx, k, recovery)
}

// checkEtcdHasNoData refuses a recovery on a node which runs no etcd or still has the data of its
// member. machined refuses these too, but it has no dry run, so without this check a dry run
// would promise a recovery that cannot happen.
func (l *local) checkEtcdHasNoData(ctx context.Context, k *kind, recovery *EtcdRecovery) error {
	refuse := func(detail string) error {
		return errInvalid(k, recovery.Name, field.ErrorList{
			field.Invalid(field.NewPath("spec", "nodeName"), recovery.Spec.NodeName, detail),
		})
	}

	status, err := safe.StateGetByID[*etcd.MembershipStatus](ctx, l.machine.Resources(), etcd.MembershipStatusID)
	if state.IsNotFoundError(err) {
		return refuse("the node does not run etcd; name a control plane node")
	}

	if err != nil {
		return fmt.Errorf("reading the etcd membership status: %w", err)
	}

	membership := status.TypedSpec()
	if membership.Phase == etcd.MembershipPhaseJoining && membership.MemberID == "" {
		return nil
	}

	return refuse(fmt.Sprintf("etcd on the node is in the phase %s, but a recovery needs the phase %s, where the node has no etcd data; "+
		"if it still has some, reset it with systemLabelsToWipe EPHEMERAL", membership.Phase, etcd.MembershipPhaseJoining))
}
