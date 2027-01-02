// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package registry

import (
	"errors"
	"io/fs"
	"iter"
	"os"
	"path/filepath"
)

// MultiPathFS is a [fs.FS] that reads from multiple paths sequentially until it finds the file.
type MultiPathFS struct {
	fsIt iter.Seq[string]
}

// NewMultiPathFS creates a new MultiPathFS. It takes an iterator of FSs which can be used multiple times asynchrously.
func NewMultiPathFS(it iter.Seq[string]) *MultiPathFS { return &MultiPathFS{fsIt: it} }

// Open opens the named file.
func (m *MultiPathFS) Open(name string) (fs.File, error) {
	return firstOf(m.fsIt, name, func(path string) (fs.File, error) { return os.Open(path) })
}

// Stat returns a [fs.FileInfo] describing the named file.
func (m *MultiPathFS) Stat(name string) (fs.FileInfo, error) {
	return firstOf(m.fsIt, name, os.Stat)
}

// firstOf returns the result for the first root which has the named file.
//
// The error is [fs.ErrNotExist] only if no root has the file. A root which can't be read is reported,
// as the file could be there.
func firstOf[T any](roots iter.Seq[string], name string, read func(path string) (T, error)) (T, error) {
	var (
		zero     T
		failures error
	)

	for root := range roots {
		abs, err := filepath.Abs(root)
		if err != nil {
			return zero, err
		}

		result, err := read(filepath.Join(abs, name))
		if err == nil {
			return result, nil
		}

		if !errors.Is(err, fs.ErrNotExist) {
			failures = errors.Join(failures, err)
		}
	}

	if failures != nil {
		return zero, failures
	}

	return zero, &fs.PathError{Op: "find", Path: name, Err: fs.ErrNotExist}
}
