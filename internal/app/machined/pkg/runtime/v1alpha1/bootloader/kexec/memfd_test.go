// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package kexec_test

import (
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siderolabs/talos/internal/app/machined/pkg/runtime/v1alpha1/bootloader/kexec"
)

func TestCopyToMemfd(t *testing.T) {
	t.Parallel()

	f, err := kexec.CopyToMemfd("vmlinuz", strings.NewReader("kernel"))
	require.NoError(t, err)

	t.Cleanup(func() { f.Close() }) //nolint:errcheck

	contents, err := io.ReadAll(f)
	require.NoError(t, err)
	assert.Equal(t, "kernel", string(contents))

	errRead := errors.New("read failed")

	_, err = kexec.CopyToMemfd("vmlinuz", iotest.ErrReader(errRead))
	require.ErrorIs(t, err, errRead)
}
