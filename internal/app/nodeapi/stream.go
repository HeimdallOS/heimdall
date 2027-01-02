// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package nodeapi

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net/http"

	"go.uber.org/zap"
)

// streamTarget finds the node a request for a stream goes to. If that is another node, it forwards
// the request, copies the answer and returns false.
func (s *Server) streamTarget(w http.ResponseWriter, r *http.Request, c *caller, req *request) (node string, local bool) {
	t, err := s.resolve(r.Context(), c, req)
	if err != nil {
		s.writeError(w, err)

		return "", false
	}

	if t.Local {
		return t.Name, true
	}

	path := resourcePath(req.kind.Plural, req.name, req.subresource)

	resp, err := s.forward(r.Context(), t, c, req.kind.nodeRole(verbGet, req.subresource), http.MethodGet, path, r.URL.Query(), nil)
	if err != nil {
		s.writeError(w, err)

		return "", false
	}

	defer resp.Body.Close() //nolint:errcheck

	copyResponse(w, resp)

	return "", false
}

// sendStream copies a stream to the client as it arrives. It waits for the first byte before it sends
// the headers, so that an error at the start still reaches the client as an HTTP error.
func (s *Server) sendStream(w http.ResponseWriter, node, contentType string, stream io.Reader) {
	body := bufio.NewReader(stream)

	// a stream without content is not an error
	if _, err := body.Peek(1); err != nil && !errors.Is(err, io.EOF) {
		// Do not reflect the node name in the client response: log it only.
		s.logger.Warn("stream failed to start", zap.String("node", node), zap.Error(err))
		s.writeError(w, badRequest("the stream failed to start"))

		return
	}

	w.Header().Set("Content-Type", contentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)

	if err := copyAndFlush(w, body); err != nil {
		s.logger.Warn("stream broke off", zap.String("node", node), zap.Error(err))
	}
}

// copyAndFlush copies r to w and flushes after every read, so that a followed stream doesn't wait in
// a buffer.
func copyAndFlush(w http.ResponseWriter, r io.Reader) error {
	flusher := http.NewResponseController(w)
	buf := make([]byte, 32*1024)

	for {
		n, err := r.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return fmt.Errorf("writing to the client: %w", werr)
			}

			if ferr := flusher.Flush(); ferr != nil {
				return fmt.Errorf("writing to the client: %w", ferr)
			}
		}

		if errors.Is(err, io.EOF) {
			return nil
		}

		if err != nil {
			return fmt.Errorf("reading the stream: %w", err)
		}
	}
}
