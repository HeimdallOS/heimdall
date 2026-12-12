// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

//go:build !linux

package diagnostics

import (
	"errors"
	"syscall"
)

// bindToDevice binds a socket to a network interface; only Linux supports it.
func bindToDevice(iface string) func(network, address string, c syscall.RawConn) error {
	if iface == "" {
		return nil
	}

	return func(string, string, syscall.RawConn) error {
		return errors.New("binding a socket to an interface is supported only on Linux")
	}
}
