// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.
package nodeapi

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"

	"go.uber.org/zap"
)

// servePacketCapture streams a live pcap capture as application/vnd.tcpdump.pcap.
// It resolves the target node and forwards to it through the cluster API when needed.
//
// Supported query parameters:
//   - interface (required) — network interface name, e.g. "eth0"
//   - promiscuous=true     — enable promiscuous mode (default false)
//   - snapLen=65536        — per-packet snapshot length in bytes
func (s *Server) servePacketCapture(w http.ResponseWriter, r *http.Request, c *caller, req *request) {
	ctx := r.Context()

	t, err := s.resolve(ctx, c, req)
	if err != nil {
		s.writeError(w, err)
		return
	}
	if !t.Local {
		resp, ferr := s.forward(ctx, t, c, req.kind.nodeRole(verbGet), http.MethodGet,
			resourcePath(req.kind.Plural, req.name, subresourceCapture), r.URL.Query(), nil)
		if ferr != nil {
			s.writeError(w, ferr)
			return
		}
		defer resp.Body.Close() //nolint:errcheck
		copyResponse(w, resp)
		return
	}

	q := r.URL.Query()
	iface := q.Get("interface")
	if iface == "" {
		http.Error(w, "interface query parameter is required", http.StatusBadRequest)
		return
	}
	promiscuous := q.Get("promiscuous") == "true"

	snapLen := uint32(65536)
	if v := q.Get("snapLen"); v != "" {
		n, err := strconv.ParseUint(v, 10, 32)
		if err != nil || n == 0 || n > math.MaxUint32 {
			http.Error(w, "snapLen: must be a positive integer", http.StatusBadRequest)
			return
		}
		snapLen = uint32(n)
	}

	rc, err := s.local.machine.PacketCapture(ctx, iface, promiscuous, snapLen)
	if err != nil {
		s.writeError(w, fmt.Errorf("packet capture: %w", err))
		return
	}
	defer rc.Close() //nolint:errcheck

	// Buffer the first byte before committing headers.
	var first bytes.Buffer
	if _, err := io.CopyN(&first, rc, 1); err != nil {
		if errors.Is(err, io.EOF) {
			// empty stream: send headers with no body
		} else {
			s.writeError(w, fmt.Errorf("stream: %w", err))
			return
		}
	}

	w.Header().Set("Content-Type", "application/vnd.tcpdump.pcap")
	w.Header().Set("Content-Disposition", `attachment; filename="capture.pcap"`)
	w.WriteHeader(http.StatusOK)
	if _, err := streamFlushCopy(w, io.MultiReader(&first, rc)); err != nil {
		s.logger.Warn("packet capture stream interrupted", zap.String("node", t.Name), zap.Error(err))
	}
}
