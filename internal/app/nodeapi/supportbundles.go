// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package nodeapi

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/siderolabs/go-talos-support/support/bundle"
	"github.com/siderolabs/go-talos-support/support/collectors"
	"go.uber.org/zap"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/siderolabs/talos/pkg/machinery/client"
	"github.com/siderolabs/talos/pkg/machinery/constants"
	"github.com/siderolabs/talos/pkg/machinery/role"
)

const (
	// supportBundleTimeout ends the collection before kube-apiserver ends the request, which it does
	// after 60 seconds. What is missing by then is listed in the archive.
	supportBundleTimeout = 45 * time.Second

	// supportBundleWorkers is how many parts of a bundle are collected at once: more than one, so
	// that a part which hangs doesn't hold up the others, and few, because every part is held in
	// memory until it is complete.
	supportBundleWorkers = 3

	// supportBundleErrors is the file in the archive that lists what could not be collected.
	supportBundleErrors = "errors.txt"
)

// serveSupportBundle sends the support bundle of a node as a zip archive, from this node or
// forwarded to the node the request names.
func (s *Server) serveSupportBundle(w http.ResponseWriter, r *http.Request, c *caller, req *request) {
	ctx := r.Context()

	t, err := s.resolve(ctx, c, req)
	if err != nil {
		s.writeError(w, err)

		return
	}

	if !t.Local {
		s.forwardSubresource(w, r, t, c, req)

		return
	}

	node, err := s.local.nodeName(ctx)
	if err != nil {
		s.writeError(w, err)

		return
	}

	if req.name != node {
		s.writeError(w, errNotFound(req.kind, req.name))

		return
	}

	w.Header().Set("Content-Type", "application/zip")

	out := &startedWriter{Writer: w}

	err = s.local.machine.SupportBundle(ctx, node, out)
	if err == nil {
		return
	}

	s.logger.Error("the support bundle is incomplete", zap.String("node", node), zap.Error(err))

	if !out.started {
		s.writeError(w, fmt.Errorf("collecting the support bundle of node %s: %w", node, err))

		return
	}

	// the client already has a part of the archive, and only a cut connection tells it that the rest
	// is missing
	abortResponse()
}

// startedWriter remembers whether anything was written.
type startedWriter struct {
	io.Writer

	started bool
}

// Write writes p.
func (w *startedWriter) Write(p []byte) (int, error) {
	w.started = true

	return w.Writer.Write(p) //nolint:wrapcheck // the error belongs to the writer it wraps
}

// SupportBundle collects what talosctl support collects from a node.
//
// It reads with the reader role, so machined itself keeps the secrets of the node out of the bundle.
func (m *machinedSocket) SupportBundle(ctx context.Context, node string, w io.Writer) error {
	ctx, cancel := context.WithTimeout(ctx, supportBundleTimeout)
	defer cancel()

	c, err := client.New(
		ctx,
		client.WithUnixSocket(constants.MachineSocketPath),
		client.WithGRPCDialOptions(
			append(
				[]grpc.DialOption{grpc.WithTransportCredentials(insecure.NewCredentials())},
				withRoles(role.MakeSet(role.Reader))...,
			)...,
		),
	)
	if err != nil {
		return fmt.Errorf("connecting to machined at %s: %w", constants.MachineSocketPath, err)
	}

	defer c.Close() //nolint:errcheck

	return writeSupportBundle(ctx, c, node, w)
}

// writeSupportBundle writes the archive until everything is collected or ctx ends. A bundle is
// needed when something on the node is broken, so a part that fails is listed in the archive and
// doesn't stop the others. An error means that the archive could not be written.
func writeSupportBundle(ctx context.Context, c *client.Client, node string, w io.Writer) error {
	var missing missingParts

	// along with the error come the parts which could be prepared
	parts, err := collectors.GetTalosNodeCollectors(ctx, func(string, ...any) {}, c)
	if err != nil {
		missing.add("list the resources, services and containers", err)
	}

	archive := bundle.NewOptions(bundle.WithArchiveOutput(w)).Archive
	queue := make(chan *collectors.Collector)

	var workers sync.WaitGroup

	for range supportBundleWorkers {
		workers.Go(func() {
			for part := range queue {
				if err := collect(part, archive); err != nil {
					missing.add(part.String(), err)
				}
			}
		})
	}

	for _, part := range collectors.WithFolder(parts, node) {
		queue <- part
	}

	close(queue)
	workers.Wait()

	if err := missing.write(archive, path.Join(node, supportBundleErrors)); err != nil {
		return err
	}

	if err := archive.Close(); err != nil {
		return fmt.Errorf("finishing the archive: %w", err)
	}

	return nil
}

// collect runs one part. The collectors were written for a command line tool, and some of them panic
// on an answer they don't expect. That must not take nodeapi down.
func collect(part *collectors.Collector, archive bundle.Archive) (err error) {
	defer func() {
		if reason := recover(); reason != nil {
			err = fmt.Errorf("the collector panicked: %v", reason)
		}
	}()

	return part.Run(archive) //nolint:wrapcheck // the caller names the part
}

// missingParts lists the parts of a support bundle which could not be collected.
type missingParts struct {
	mu    sync.Mutex
	lines []string
}

func (m *missingParts) add(part string, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.lines = append(m.lines, fmt.Sprintf("%s: %s\n", part, err))
}

func (m *missingParts) write(archive bundle.Archive, name string) error {
	if len(m.lines) == 0 {
		return nil
	}

	if err := archive.Write(name, []byte(strings.Join(m.lines, ""))); err != nil {
		return fmt.Errorf("writing %s: %w", name, err)
	}

	return nil
}
