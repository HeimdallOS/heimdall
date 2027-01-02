// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package nodeapi

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
)

const (
	// defaultSnapLen is how many bytes of a packet are captured unless the request says otherwise.
	defaultSnapLen = 65536

	// defaultCaptureDuration is the maximum capture duration when the request does not specify one.
	defaultCaptureDuration = 60 * time.Second

	// defaultCaptureMaxSize is the maximum bytes transferred when the request does not specify one.
	defaultCaptureMaxSize int64 = 10 << 20 // 10 MiB

	// maxCaptureDuration is the longest capture a request can ask for.
	maxCaptureDuration = 10 * time.Minute
	// maxCaptureSize is the largest capture a request can ask for.
	maxCaptureSize int64 = 100 << 20 // 100 MiB
	// maxConcurrentCaptures is the number of simultaneous packet captures allowed per node.
	maxConcurrentCaptures = 3
)

// servePacketCapture streams the packets on a network interface of a node in the pcap format until the
// client disconnects or a limit (duration or size) is reached. The query names the interface;
// promiscuous=true, snapLen, maxDuration and maxSize are optional.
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

	dur, err := parseCaptureDuration(query)
	if err != nil {
		s.writeError(w, err)

		return
	}

	maxSize, err := parseCaptureMaxSize(query)
	if err != nil {
		s.writeError(w, err)

		return
	}

	// Acquire a capture slot to bound the number of simultaneous captures.
	select {
	case s.captureSlots <- struct{}{}:
	default:
		s.writeError(w, apierrors.NewTooManyRequests(
			fmt.Sprintf("too many concurrent packet captures on this node (limit %d)", maxConcurrentCaptures), 0))

		return
	}

	defer func() { <-s.captureSlots }()

	// Apply the duration limit via context cancellation.
	ctx, cancel := context.WithTimeout(r.Context(), dur)
	defer cancel()

	packets, err := s.local.machine.PacketCapture(ctx, link, query.Get("promiscuous") == "true", snapLen)
	if err != nil {
		s.writeError(w, err)

		return
	}

	defer packets.Close() //nolint:errcheck

	w.Header().Set("Content-Disposition", `attachment; filename="capture.pcap"`)
	s.sendStream(w, node, "application/vnd.tcpdump.pcap", io.LimitReader(packets, maxSize))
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

// parseCaptureDuration reads the maxDuration parameter; defaults to defaultCaptureDuration.
func parseCaptureDuration(query url.Values) (time.Duration, error) {
	value := query.Get("maxDuration")
	if value == "" {
		return defaultCaptureDuration, nil
	}

	d, err := time.ParseDuration(value)
	if err != nil || d <= 0 {
		return 0, badRequest("maxDuration must be a positive duration such as 30s or 2m, not %q", value)
	}

	if d > maxCaptureDuration {
		return 0, badRequest("maxDuration must be at most %s, not %q", maxCaptureDuration, value)
	}

	return d, nil
}

// parseCaptureMaxSize reads the maxSize parameter (bytes); defaults to defaultCaptureMaxSize.
func parseCaptureMaxSize(query url.Values) (int64, error) {
	value := query.Get("maxSize")
	if value == "" {
		return defaultCaptureMaxSize, nil
	}

	n, err := strconv.ParseInt(value, 10, 64)
	if err != nil || n <= 0 {
		return 0, badRequest("maxSize must be a positive number of bytes, not %q", value)
	}

	if n > maxCaptureSize {
		return 0, badRequest("maxSize must be at most %d bytes, not %q", maxCaptureSize, value)
	}

	return n, nil
}
