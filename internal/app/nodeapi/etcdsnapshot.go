// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package nodeapi

import (
	"bufio"
	"io"
	"net/http"

	"go.uber.org/zap"
)

// serveEtcdSnapshot sends an etcd snapshot of the node the request names, from this node or
// forwarded to that node.
func (s *Server) serveEtcdSnapshot(w http.ResponseWriter, r *http.Request, c *caller, req *request) {
	ctx := r.Context()

	t, err := s.resolve(ctx, c, req)
	if err != nil {
		s.writeError(w, err)

		return
	}

	if !t.Local {
		s.forwardEtcdSnapshot(w, r, t, c, req)

		return
	}

	pr, pw := io.Pipe()

	// without this, machined's stream would wait for a reader forever when the client is gone
	defer pr.Close() //nolint:errcheck

	go func() {
		pw.CloseWithError(s.local.machine.EtcdSnapshot(ctx, pw))
	}()

	s.sendEtcdSnapshot(w, t.Name, pr)
}

// forwardEtcdSnapshot asks the node that holds the etcd member for the snapshot and passes it on.
func (s *Server) forwardEtcdSnapshot(w http.ResponseWriter, r *http.Request, t target, c *caller, req *request) {
	path := resourcePath(req.kind.Plural, req.name, subresourceSnapshot)

	resp, err := s.forward(r.Context(), t, c, req.kind.nodeRole(verbGet, req.subresource), http.MethodGet, path, r.URL.Query(), nil)
	if err != nil {
		s.writeError(w, err)

		return
	}

	defer resp.Body.Close() //nolint:errcheck

	if resp.StatusCode != http.StatusOK {
		copyResponse(w, resp)

		return
	}

	s.sendEtcdSnapshot(w, t.Name, resp.Body)
}

// sendEtcdSnapshot copies a snapshot to the client. It waits for the first byte before it sends the
// headers, so that an error at the start still reaches the client as an HTTP error.
func (s *Server) sendEtcdSnapshot(w http.ResponseWriter, node string, snapshot io.Reader) {
	body := bufio.NewReader(snapshot)

	if _, err := body.Peek(1); err != nil {
		// Do not reflect the node name in the client response: log it only.
		s.logger.Warn("etcd snapshot failed to start", zap.String("node", node), zap.Error(err))
		s.writeError(w, badRequest("the etcd snapshot failed to start"))

		return
	}

	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", `attachment; filename="etcd-snapshot.db"`)
	w.WriteHeader(http.StatusOK)

	if _, err := io.Copy(w, body); err != nil {
		s.logger.Error("etcd snapshot broke off", zap.String("node", node), zap.Error(err))
		abortResponse()
	}
}

// abortResponse cuts the connection to the client. After the headers are sent this is the only way
// to show that the body is incomplete: if the handler returned, the client would take the part it
// has for the whole file.
func abortResponse() {
	panic(http.ErrAbortHandler) //nolint:forbidigo // net/http recovers this value and only closes the connection
}
