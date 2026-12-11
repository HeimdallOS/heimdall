// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package main

import (
	"go/ast"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	_ "github.com/siderolabs/talos/cmd/talosctl/acompat" // same imports as the talosctl binary
	talosctlcmd "github.com/siderolabs/talos/cmd/talosctl/cmd"
)

// talosctlDir holds the sources of the talosctl command tree.
const talosctlDir = "cmd/talosctl"

// collectTalosctl walks the talosctl command tree and lists every command and its own flags.
func collectTalosctl(ix *sourceIndex) (commands, flags []Item, err error) {
	uses, err := indexCobraUses(ix)
	if err != nil {
		return nil, nil, err
	}

	var walk func(c *cobra.Command, id string)

	walk = func(c *cobra.Command, id string) {
		item := Item{
			ID:         id,
			Name:       c.CommandPath(),
			Source:     commandSource(ix, c, uses),
			Doc:        c.Short,
			Aliases:    c.Aliases,
			Deprecated: c.Deprecated != "",
			Hidden:     c.Hidden,
		}

		c.LocalFlags().VisitAll(func(f *pflag.Flag) {
			item.Flags = append(item.Flags, "--"+f.Name)

			flags = append(flags, Item{
				ID:         id + ".--" + f.Name,
				Name:       c.CommandPath() + " --" + f.Name,
				Source:     item.Source,
				Doc:        f.Usage,
				Type:       f.Value.Type(),
				Deprecated: f.Deprecated != "",
				Hidden:     f.Hidden,
			})
		})

		sort.Strings(item.Flags)

		commands = append(commands, item)

		for _, sub := range c.Commands() {
			walk(sub, id+"."+sub.Name())
		}
	}

	walk(talosctlcmd.RootCommand(), "talosctl")

	return commands, flags, nil
}

// commandSource finds where a command is defined: the function it runs, or else
// the cobra.Command literal with its name in Use.
func commandSource(ix *sourceIndex, c *cobra.Command, uses map[string][]string) string {
	for _, fn := range []any{c.RunE, c.Run} {
		v := reflect.ValueOf(fn)
		if v.IsNil() {
			continue
		}

		if f := runtime.FuncForPC(v.Pointer()); f != nil {
			file, line := f.FileLine(v.Pointer())

			return ix.relPath(file) + ":" + strconv.Itoa(line)
		}
	}

	candidates := uses[c.Name()]
	if len(candidates) == 0 {
		return ""
	}

	// Several commands may share a name; prefer the file under a directory named
	// after one of the parent commands.
	for p := c.Parent(); p != nil; p = p.Parent() {
		for _, cand := range candidates {
			if strings.Contains(cand, "/"+p.Name()+"/") || strings.Contains(cand, "/"+p.Name()+".go") {
				return cand
			}
		}
	}

	return candidates[0]
}

// indexCobraUses maps the first word of every Use: field of a cobra.Command literal
// to its locations.
func indexCobraUses(ix *sourceIndex) (map[string][]string, error) {
	uses := map[string][]string{}

	err := filepath.WalkDir(filepath.Join(ix.root, talosctlDir), func(path string, d os.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return err
		}

		rel, err := filepath.Rel(ix.root, path)
		if err != nil {
			return err
		}

		for _, f := range ix.dir(filepath.ToSlash(rel)).files {
			ast.Inspect(f, func(n ast.Node) bool {
				kv, ok := n.(*ast.KeyValueExpr)
				if !ok {
					return true
				}

				if key, ok := kv.Key.(*ast.Ident); !ok || key.Name != "Use" {
					return true
				}

				value, ok := stringValue(kv.Value)
				if !ok {
					return true
				}

				if fields := strings.Fields(value); len(fields) > 0 {
					uses[fields[0]] = append(uses[fields[0]], ix.location(ix.fset.Position(kv.Pos())))
				}

				return true
			})
		}

		return nil
	})

	return uses, err
}
