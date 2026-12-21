// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package imager

import (
	"fmt"
	"os"
	"strings"

	"github.com/HeimdallOS/image-builder/recipe"
	"github.com/HeimdallOS/image-builder/recipe/catalog"
	"github.com/siderolabs/gen/xerrors"
	"github.com/spf13/cobra"

	"github.com/siderolabs/talos/pkg/imager/profile"
	"github.com/siderolabs/talos/pkg/machinery/version"
)

// recipeFlags are the flags that build from an image recipe.
var recipeFlags struct {
	path    string
	catalog string
}

// customizationFlags describe the same things as a recipe. They cannot be
// combined with --recipe, because the recipe ID would then not describe
// the image.
var customizationFlags = []string{
	"system-extension-image", "extra-kernel-arg", "meta", "overlay-name", "overlay-image", "overlay-option",
}

// recipeCmd groups the commands that work with recipes without building.
var recipeCmd = &cobra.Command{
	Use:   "recipe",
	Short: "Work with image recipes",
}

var recipeIDCmd = &cobra.Command{
	Use:   "id <recipe.yaml>",
	Short: "Print the ID of an image recipe without building anything",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		r, err := readRecipe(args[0])
		if err != nil {
			return err
		}

		fmt.Fprintln(cmd.OutOrStdout(), r.ID())

		return nil
	},
}

func init() {
	rootCmd.PersistentFlags().StringVar(&recipeFlags.path, "recipe", "",
		"Build from an image recipe: extensions by name, kernel arguments, overlay and META values. Cannot be combined with "+
			"--system-extension-image, --extra-kernel-arg, --meta and the overlay flags")
	rootCmd.PersistentFlags().StringVar(&recipeFlags.catalog, "extensions-catalog", "",
		"Resolve the extensions of --recipe with this catalog instead of the one built into the imager")

	recipeCmd.AddCommand(recipeIDCmd)
	rootCmd.AddCommand(recipeCmd)
}

// applyRecipe resolves the recipe given with --recipe for the version of
// this imager and the target architecture, and sets the customization
// flags from it, so the rest of the command builds the image as if the
// user had typed them. It prints the recipe ID first.
func applyRecipe(cmd *cobra.Command, baseProfile string) error {
	if recipeFlags.path == "" {
		return nil
	}

	if baseProfile == "-" {
		return xerrors.NewTaggedf[profile.InvalidInputTag]("--recipe needs a profile name such as iso or installer, not a profile on standard input")
	}

	for _, name := range customizationFlags {
		if cmd.Flags().Changed(name) {
			return xerrors.NewTaggedf[profile.InvalidInputTag]("--recipe cannot be combined with --%s: put the customization into the recipe", name)
		}
	}

	r, err := readRecipe(recipeFlags.path)
	if err != nil {
		return err
	}

	cat, err := loadCatalog(recipeFlags.catalog)
	if err != nil {
		return err
	}

	plan, err := cat.Resolve(r, version.Tag, cmdFlags.Arch)
	if err != nil {
		return xerrors.NewTaggedf[profile.InvalidInputTag]("recipe %s: %w", recipeFlags.path, err)
	}

	fmt.Fprintf(os.Stderr, "recipe ID: %s\ninstaller tag for this recipe and version: installer:%s-%s\n", r.ID(), r.ID(), version.Tag)

	return setCustomizationFlags(cmd, plan)
}

// setCustomizationFlags sets the flags through cobra, so that they are
// parsed and validated exactly like flags typed by the user.
func setCustomizationFlags(cmd *cobra.Command, plan *catalog.Plan) error {
	for _, arg := range plan.ImagerArgs() {
		name, value, _ := strings.Cut(strings.TrimPrefix(arg, "--"), "=")

		if err := cmd.Flags().Set(name, value); err != nil {
			return xerrors.NewTaggedf[profile.InvalidInputTag]("setting --%s from the recipe: %w", name, err)
		}
	}

	return nil
}

func readRecipe(path string) (*recipe.Recipe, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, xerrors.NewTaggedf[profile.InvalidInputTag]("reading recipe: %w", err)
	}

	r, err := recipe.Parse(data)
	if err != nil {
		return nil, xerrors.NewTaggedf[profile.InvalidInputTag]("recipe %s: %w", path, err)
	}

	return r, nil
}

func loadCatalog(path string) (*catalog.Catalog, error) {
	if path == "" {
		c, err := catalog.Default()
		if err != nil {
			return nil, fmt.Errorf("loading the built-in extensions catalog: %w", err)
		}

		return c, nil
	}

	data, err := os.ReadFile(path)
	if err != nil {
		return nil, xerrors.NewTaggedf[profile.InvalidInputTag]("reading extensions catalog: %w", err)
	}

	c, err := catalog.Load(data)
	if err != nil {
		return nil, xerrors.NewTaggedf[profile.InvalidInputTag]("extensions catalog %s: %w", path, err)
	}

	return c, nil
}
