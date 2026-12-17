// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

// Package cluster implements "cluster" subcommands.
package cluster

import (
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/siderolabs/talos/cmd/talosctl/pkg/talos/safeout"
	clientconfig "github.com/siderolabs/talos/pkg/machinery/client/config"
	"github.com/siderolabs/talos/pkg/provision"
	"github.com/siderolabs/talos/pkg/provision/providers"
)

const (
	// ProvisionerFlagName is the flag with which the provisioner is configured.
	ProvisionerFlagName = "provisioner"

	// defaultClusterName names a local cluster when --name is not given.
	defaultClusterName = "heimdallos-default"
	// legacyClusterName is the default name of clusters created with Talos.
	legacyClusterName = "talos-default"
)

// Cmd represents the cluster command.
var Cmd = &cobra.Command{
	Use:   "cluster",
	Short: "A collection of commands for managing local docker-based or QEMU-based clusters",
	PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
		applyLegacyName(cmd, safeout.Stderr())

		return nil
	},
}

// CmdOps are the options for the cluster command.
type CmdOps struct {
	StateDir    string
	ClusterName string
	// RemoteEndpoint, when set, routes cluster lifecycle (create/destroy/
	// show) to a remote-provision gRPC daemon at host:port.
	RemoteEndpoint string
}

// PersistentFlags are the persistent flags of the cluster command.
var PersistentFlags CmdOps

var provisionerName string

var (
	// DefaultStateDir is the default location of the cluster related file state.
	DefaultStateDir string
	// DefaultCNIDir is the default location of the CNI binaries.
	DefaultCNIDir string
)

func init() {
	talosDir, err := clientconfig.GetTalosDirectory()
	if err == nil {
		DefaultStateDir = filepath.Join(talosDir, "clusters")
		DefaultCNIDir = filepath.Join(talosDir, "cni")
	}

	Cmd.PersistentFlags().StringVar(&PersistentFlags.StateDir, "state", DefaultStateDir, "directory path to store cluster state")
	Cmd.PersistentFlags().StringVar(&PersistentFlags.ClusterName, "name", defaultClusterName,
		"the name of the cluster; commands other than create use an existing "+legacyClusterName+" cluster when no "+defaultClusterName+" cluster exists")
	Cmd.PersistentFlags().StringVar(&PersistentFlags.RemoteEndpoint, "remote-endpoint", "",
		"host:port of a talosctl remote-provision-launch server to delegate provisioning to; when set, no local QEMU is required")
}

// applyLegacyName makes the commands that look up a cluster find one created with Talos.
//
// Without --name, they would look for the new default and miss an existing talos-default
// cluster. create is left out: it must make a new cluster, not reuse the old one.
func applyLegacyName(cmd *cobra.Command, out io.Writer) {
	if isCreate(cmd) || PersistentFlags.RemoteEndpoint != "" {
		return
	}

	name := resolveName(PersistentFlags.StateDir, PersistentFlags.ClusterName, cmd.Flags().Changed("name"))
	if name == PersistentFlags.ClusterName {
		return
	}

	PersistentFlags.ClusterName = name

	_, _ = fmt.Fprintf(out, "WARNING: no --name given; using the existing cluster %q (the default for new clusters is %q); pass --name to choose another\n",
		legacyClusterName, defaultClusterName)
}

// isCreate reports whether cmd is the create command or one of its subcommands.
func isCreate(cmd *cobra.Command) bool {
	for c := cmd; c != nil; c = c.Parent() {
		if c.Name() == "create" {
			return true
		}
	}

	return false
}

// resolveName returns the name of the cluster to look up.
//
// It is the legacy name only when no name was given, no cluster has the new default
// and a cluster with the legacy name has state.
func resolveName(stateDir, current string, nameGiven bool) string {
	// An empty state directory would make the paths relative to the working directory.
	if nameGiven || stateDir == "" {
		return current
	}

	if hasState(stateDir, defaultClusterName) || !hasState(stateDir, legacyClusterName) {
		return current
	}

	return legacyClusterName
}

// hasState reports whether the cluster has the state file its provisioner wrote.
func hasState(stateDir, name string) bool {
	info, err := os.Stat(filepath.Join(stateDir, name, provision.StateFileName))

	return err == nil && info.Mode().IsRegular()
}

// AddProvisionerFlag adds the provisioner flag to a command.
func AddProvisionerFlag(cmd *cobra.Command) {
	cmd.Flags().StringVar(&provisionerName, ProvisionerFlagName, providers.DockerProviderName, "cluster provisioner to use")
}
