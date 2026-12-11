// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package diagnostics

import (
	"syscall"

	"golang.org/x/sys/unix"
)

// bindToDevice returns a socket control function that binds the socket to the
// network interface iface, so that packets leave through it whatever the routes say.
// It returns nil when iface is empty.
func bindToDevice(iface string) func(network, address string, c syscall.RawConn) error {
	if iface == "" {
		return nil
	}

	return func(_, _ string, c syscall.RawConn) error {
		var sockErr error

		if err := c.Control(func(fd uintptr) {
			sockErr = unix.SetsockoptString(int(fd), unix.SOL_SOCKET, unix.SO_BINDTODEVICE, iface)
		}); err != nil {
			return err
		}

		return sockErr
	}
}
