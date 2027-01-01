// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.
package nodeapi

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"

	"go.uber.org/zap"
)

// serveKernelLog streams the kernel ring buffer (dmesg) as application/octet-stream.
// It resolves the target node and forwards to it through the cluster API when needed.
//
// Supported query parameters:
//   - follow=true  — keep streaming new messages until the client disconnects
//   - tail=true    — start from the most recent messages
func (s *Server) serveKernelLog(w http.ResponseWriter, r *http.Request, c *caller, req *request) {
	ctx := r.Context()

	t, err := s.resolve(ctx, c, req)
	if err != nil {
		s.writeError(w, err)
		return
	}
	if !t.Local {
		resp, ferr := s.forward(ctx, t, c, req.kind.nodeRole(verbGet), http.MethodGet,
			resourcePath(req.kind.Plural, req.name, subresourceStream), r.URL.Query(), nil)
		if ferr != nil {
			s.writeError(w, ferr)
			return
		}
		defer resp.Body.Close() //nolint:errcheck
		copyResponse(w, resp)
		return
	}

	q := r.URL.Query()
	follow := q.Get("follow") == "true"
	tail := q.Get("tail") == "true"

	rc, err := s.local.machine.Dmesg(ctx, follow, tail)
	if err != nil {
		s.writeError(w, fmt.Errorf("dmesg: %w", err))
		return
	}
	defer rc.Close() //nolint:errcheck

	// Buffer the first byte before committing to a 200 response.
	var first bytes.Buffer
	if _, err := io.CopyN(&first, rc, 1); err != nil {
		if errors.Is(err, io.EOF) {
			// empty stream: send headers with no body
		} else {
			s.writeError(w, fmt.Errorf("stream: %w", err))
			return
		}
	}

	w.Header().Set("Content-Type", "application/octet-stream")
	w.WriteHeader(http.StatusOK)
	if _, err := streamFlushCopy(w, io.MultiReader(&first, rc)); err != nil {
		s.logger.Warn("dmesg stream interrupted", zap.String("node", t.Name), zap.Error(err))
	}
}
