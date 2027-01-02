// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.
package nodeapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"

	"go.uber.org/zap"
)

// serveFileList returns a JSON array of FileInfo objects for the given path.
// GET /apis/.../nodefiles/{name}/list?root=/etc[&recurse=true][&depth=2]
func (s *Server) serveFileList(w http.ResponseWriter, r *http.Request, c *caller, req *request) {
	ctx := r.Context()

	t, err := s.resolve(ctx, c, req)
	if err != nil {
		s.writeError(w, err)
		return
	}
	if !t.Local {
		resp, ferr := s.forward(ctx, t, c, req.kind.nodeRole(verbGet), http.MethodGet,
			resourcePath(req.kind.Plural, req.name, subresourceList), r.URL.Query(), nil)
		if ferr != nil {
			s.writeError(w, ferr)
			return
		}
		defer resp.Body.Close() //nolint:errcheck
		copyResponse(w, resp)
		return
	}

	q := r.URL.Query()
	root := q.Get("root")
	if root == "" {
		root = "/"
	}
	recurse := q.Get("recurse") == "true"
	var depth int32
	if v := q.Get("depth"); v != "" {
		n, err := strconv.ParseInt(v, 10, 32)
		if err != nil {
			http.Error(w, "depth: must be an integer", http.StatusBadRequest)
			return
		}
		depth = int32(n)
	}

	files, err := s.local.machine.ListFiles(ctx, root, recurse, depth)
	if err != nil {
		s.writeError(w, fmt.Errorf("list files: %w", err))
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(files)
}

// serveFileRead streams the contents of a file as application/octet-stream.
// GET /apis/.../nodefiles/{name}/read?path=/etc/hosts
func (s *Server) serveFileRead(w http.ResponseWriter, r *http.Request, c *caller, req *request) {
	ctx := r.Context()

	t, err := s.resolve(ctx, c, req)
	if err != nil {
		s.writeError(w, err)
		return
	}
	if !t.Local {
		resp, ferr := s.forward(ctx, t, c, req.kind.nodeRole(verbGet), http.MethodGet,
			resourcePath(req.kind.Plural, req.name, subresourceRead), r.URL.Query(), nil)
		if ferr != nil {
			s.writeError(w, ferr)
			return
		}
		defer resp.Body.Close() //nolint:errcheck
		copyResponse(w, resp)
		return
	}

	path := r.URL.Query().Get("path")
	if path == "" {
		http.Error(w, "path query parameter is required", http.StatusBadRequest)
		return
	}

	rc, err := s.local.machine.ReadFile(ctx, path)
	if err != nil {
		s.writeError(w, fmt.Errorf("read file: %w", err))
		return
	}
	defer rc.Close() //nolint:errcheck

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
		s.logger.Warn("file read interrupted", zap.String("node", t.Name), zap.Error(err))
	}
}
