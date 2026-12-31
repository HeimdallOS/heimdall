// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

// Package imagecache prepares the files of an image cache for registryd.
package imagecache

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
)

const (
	readable   = 0o444
	searchable = 0o111
)

// MakeReadable lets every user read what is under root, because registryd does not run as root.
//
// The files have the umask of the person who built the cache, so they can be closed to other users.
// Who gets as far as root is up to the directory above it.
func MakeReadable(root string) error {
	var directories []string

	if err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case entry.IsDir():
			directories = append(directories, path)

			return nil
		case entry.Type().IsRegular():
			return addMode(path, readable)
		default:
			return nil // chmod would follow a symlink out of the cache
		}
	}); err != nil {
		return fmt.Errorf("making the image cache readable: %w", err)
	}

	// root is the last one, so a closed root shows that somebody has to call this again
	for _, directory := range slices.Backward(directories) {
		if err := addMode(directory, readable|searchable); err != nil {
			return fmt.Errorf("making the image cache readable: %w", err)
		}
	}

	return nil
}

func addMode(path string, bits fs.FileMode) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err //nolint:wrapcheck // names the path already
	}

	mode := info.Mode().Perm()
	if mode&bits == bits {
		return nil
	}

	return os.Chmod(path, mode|bits) //nolint:wrapcheck // names the path already
}
