// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

//nolint:testpackage // the flags under test are package state
package imager

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HeimdallOS/image-builder/recipe"
	"github.com/stretchr/testify/require"

	installerexitcode "github.com/siderolabs/talos/pkg/installer/exitcode"
	"github.com/siderolabs/talos/pkg/machinery/constants"
	"github.com/siderolabs/talos/pkg/machinery/version"
)

const (
	testDigest  = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	testCatalog = `
extensions:
  - name: iscsi-tools
    images:
      - since: v1.15.0-0
        image: example.com/iscsi-tools:v1@` + testDigest + `
`
	testRecipe = `
extensions: [iscsi-tools]
kernelArgs: [console=ttyS0]
meta: [{key: 10, value: "a=b"}]
`
)

func writeFile(t *testing.T, name, content string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), name)
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))

	return path
}

// resetFlags restores the package flag state after a test that changed it.
func resetFlags(t *testing.T) {
	t.Helper()

	savedCmd, savedRecipe, savedTag := cmdFlags, recipeFlags, version.Tag

	t.Cleanup(func() {
		cmdFlags, recipeFlags, version.Tag = savedCmd, savedRecipe, savedTag

		for _, name := range customizationFlags {
			rootCmd.Flags().Lookup(name).Changed = false
		}

		rootCmd.SetArgs(nil)
		rootCmd.SetOut(nil)
	})
}

func TestRecipeIDPrintsTheIDWithoutBuilding(t *testing.T) {
	resetFlags(t)

	path := writeFile(t, "recipe.yaml", testRecipe)
	r, err := recipe.Parse([]byte(testRecipe))
	require.NoError(t, err)

	var out bytes.Buffer

	rootCmd.SetOut(&out)
	rootCmd.SetArgs([]string{"recipe", "id", path})

	require.NoError(t, execute())
	require.Equal(t, r.ID()+"\n", out.String())
}

func TestRecipeSetsTheCustomizationFlags(t *testing.T) {
	resetFlags(t)

	version.Tag = "v1.15.0"
	recipeFlags.path = writeFile(t, "recipe.yaml", testRecipe)
	recipeFlags.catalog = writeFile(t, "catalog.yaml", testCatalog)
	cmdFlags.Arch = "amd64"

	require.NoError(t, applyRecipe(rootCmd, "iso"))

	require.Equal(t, []string{"example.com/iscsi-tools:v1@" + testDigest}, cmdFlags.SystemExtensionImages)
	require.Equal(t, []string{"console=ttyS0"}, cmdFlags.ExtraKernelArgs)
	require.Equal(t, []string{"0xa=a=b"}, cmdFlags.MetaValues.GetSlice())
}

func TestRecipeIsRejectedWithAReason(t *testing.T) {
	tests := []struct {
		name    string
		recipe  string
		flag    string
		profile string
		wantErr string
	}{
		{
			name:    "cannot be combined with an extension flag",
			recipe:  testRecipe,
			flag:    "system-extension-image",
			profile: "iso",
			wantErr: "--recipe cannot be combined with --system-extension-image",
		},
		{
			name:    "needs a profile name",
			recipe:  testRecipe,
			profile: "-",
			wantErr: "--recipe needs a profile name",
		},
		{
			name:    "names an extension the catalog does not know",
			recipe:  "extensions: [drbd]",
			profile: "iso",
			wantErr: `no extension named "drbd"`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resetFlags(t)

			version.Tag = "v1.15.0"
			recipeFlags.path = writeFile(t, "recipe.yaml", tt.recipe)
			recipeFlags.catalog = writeFile(t, "catalog.yaml", testCatalog)

			if tt.flag != "" {
				require.NoError(t, rootCmd.Flags().Set(tt.flag, "example.com/x@"+testDigest))
			}

			err := applyRecipe(rootCmd, tt.profile)
			require.Error(t, err)
			require.True(t, strings.Contains(err.Error(), tt.wantErr), "error %q does not contain %q", err, tt.wantErr)
			require.Equal(t, constants.ExitInvalidInput, installerexitcode.Resolve(err))
		})
	}
}
