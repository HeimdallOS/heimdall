// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

// Package servicefiles writes the files that machined hands to a service, such as its certificate.
package servicefiles

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/siderolabs/talos/internal/pkg/selinux"
)

// Dir is a directory that only machined and one service can read.
type Dir struct {
	Path string
	// Owner is the user and group of the service; -1 keeps the owner, which tests need.
	Owner int
	// Label is the SELinux label of the directory and its files; an empty one is not set.
	Label string
}

// File is a file in a Dir.
type File struct {
	Name     string
	Contents []byte
}

// Write creates the directory and writes the files in the given order.
//
// Each file is replaced in one rename, so that the service never reads a half-written one. A file
// with the same contents is left untouched.
func (d Dir) Write(files ...File) error {
	if err := os.MkdirAll(d.Path, 0o700); err != nil {
		return fmt.Errorf("error creating %q: %w", d.Path, err)
	}

	if err := d.handOver(d.Path); err != nil {
		return err
	}

	for _, file := range files {
		if err := d.writeFile(file); err != nil {
			return err
		}
	}

	return nil
}

// Remove deletes the directory with all files.
func (d Dir) Remove() error {
	if err := os.RemoveAll(d.Path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("error removing %q: %w", d.Path, err)
	}

	return nil
}

func (d Dir) writeFile(file File) error {
	path := filepath.Join(d.Path, file.Name)

	if existing, err := os.ReadFile(path); err == nil && bytes.Equal(existing, file.Contents) {
		return nil
	}

	tmp := path + ".tmp"

	if err := os.WriteFile(tmp, file.Contents, 0o400); err != nil {
		return fmt.Errorf("error writing %q: %w", tmp, err)
	}

	if err := d.handOver(tmp); err != nil {
		return err
	}

	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("error replacing %q: %w", path, err)
	}

	return nil
}

// handOver gives a path the owner and the label of the service.
func (d Dir) handOver(path string) error {
	if err := os.Chown(path, d.Owner, d.Owner); err != nil {
		return fmt.Errorf("error changing the owner of %q: %w", path, err)
	}

	if err := selinux.SetLabel(path, d.Label); err != nil {
		return fmt.Errorf("error labeling %q: %w", path, err)
	}

	return nil
}
