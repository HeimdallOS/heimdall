// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package cmd

import "github.com/spf13/cobra"

// RootCommand returns the root of the talosctl command tree.
//
// The feature inventory generator in tests/inventory walks the tree to list every
// command and flag.
func RootCommand() *cobra.Command {
	return rootCmd
}
