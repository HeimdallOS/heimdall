// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package kexec

import (
	"fmt"
	"io"
	"os"

	"golang.org/x/sys/unix"
)

// CopyToMemfd copies a kernel or an initramfs into a memfd, ready to be read from the start.
//
// SELinux checks the label of the files given to kexec_file_load. A memfd has the domain of
// machined, which the policy allows, while a file on the boot partition has no label.
func CopyToMemfd(name string, src io.Reader) (*os.File, error) {
	fd, err := unix.MemfdCreate(name, unix.MFD_CLOEXEC)
	if err != nil {
		return nil, fmt.Errorf("failed to create a memfd for %s: %w", name, err)
	}

	f := os.NewFile(uintptr(fd), name)

	if _, err = io.Copy(f, src); err != nil {
		f.Close() //nolint:errcheck

		return nil, fmt.Errorf("failed to copy %s to a memfd: %w", name, err)
	}

	if _, err = f.Seek(0, io.SeekStart); err != nil {
		f.Close() //nolint:errcheck

		return nil, fmt.Errorf("failed to seek in the memfd of %s: %w", name, err)
	}

	return f, nil
}
