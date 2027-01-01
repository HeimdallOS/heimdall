// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package nodeapi

import (
	"net/http"
)

// serveKernelLog streams the kernel messages of a node as text. With follow=true the stream goes on
// with new messages until the client disconnects, with tail=true it leaves out the old ones.
func (s *Server) serveKernelLog(w http.ResponseWriter, r *http.Request, c *caller, req *request) {
	node, local := s.streamTarget(w, r, c, req)
	if !local {
		return
	}

	query := r.URL.Query()

	messages, err := s.local.machine.Dmesg(r.Context(), query.Get("follow") == "true", query.Get("tail") == "true")
	if err != nil {
		s.writeError(w, err)

		return
	}

	defer messages.Close() //nolint:errcheck

	s.sendStream(w, node, "text/plain; charset=utf-8", messages)
}
