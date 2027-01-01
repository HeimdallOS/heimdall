// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package nodeapi

import (
	"net/http"
	"net/url"
	"strconv"
)

// defaultSnapLen is how many bytes of a packet are captured unless the request says otherwise.
const defaultSnapLen = 65536

// servePacketCapture streams the packets on a network interface of a node in the pcap format until the
// client disconnects. The query names the interface; promiscuous=true and snapLen are optional.
func (s *Server) servePacketCapture(w http.ResponseWriter, r *http.Request, c *caller, req *request) {
	node, local := s.streamTarget(w, r, c, req)
	if !local {
		return
	}

	query := r.URL.Query()

	link := query.Get("interface")
	if link == "" {
		s.writeError(w, badRequest("name the network interface to capture on, such as interface=eth0"))

		return
	}

	snapLen, err := parseSnapLen(query)
	if err != nil {
		s.writeError(w, err)

		return
	}

	packets, err := s.local.machine.PacketCapture(r.Context(), link, query.Get("promiscuous") == "true", snapLen)
	if err != nil {
		s.writeError(w, err)

		return
	}

	defer packets.Close() //nolint:errcheck

	w.Header().Set("Content-Disposition", `attachment; filename="capture.pcap"`)
	s.sendStream(w, node, "application/vnd.tcpdump.pcap", packets)
}

// parseSnapLen reads the snapLen parameter.
func parseSnapLen(query url.Values) (uint32, error) {
	value := query.Get("snapLen")
	if value == "" {
		return defaultSnapLen, nil
	}

	n, err := strconv.ParseUint(value, 10, 32)
	if err != nil || n == 0 {
		return 0, badRequest("snapLen must be a positive number of bytes, not %q", value)
	}

	return uint32(n), nil
}
