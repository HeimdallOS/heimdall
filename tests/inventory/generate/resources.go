// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/siderolabs/talos/pkg/machinery/resources"
)

// resourcesDir holds the definitions of the COSI resources.
const resourcesDir = "pkg/machinery/resources"

// resourceConst is the constant that names a resource type, with its directory.
type resourceConst struct {
	constDecl

	dir string
}

// collectResources lists every COSI resource type registered by resources.All.
func collectResources(ix *sourceIndex) ([]Item, error) {
	consts, err := indexResourceTypeConsts(ix)
	if err != nil {
		return nil, err
	}

	all := resources.All()
	items := make([]Item, 0, len(all))

	for _, r := range all {
		rd := r.ResourceDefinition()

		typ := string(rd.Type)

		item := Item{
			ID:        "resource." + typ,
			Name:      typ,
			Namespace: string(rd.DefaultNamespace),
		}

		for _, alias := range rd.Aliases {
			if string(alias) != typ {
				item.Aliases = append(item.Aliases, string(alias))
			}
		}

		if c, ok := consts[typ]; ok {
			// FooType names the Foo resource; prefer the doc comment of the type itself.
			goName := strings.TrimSuffix(c.name, "Type")
			item.GoType = filepath.Base(c.dir) + "." + goName
			item.Source = ix.location(c.pos)
			item.Doc = summary(c.doc)

			if t, ok := ix.dir(c.dir).types[goName]; ok {
				item.Source = ix.location(t.pos)

				if doc := summary(t.doc); doc != "" {
					item.Doc = doc
				}

				item.Deprecated = isDeprecated(t.doc)
			}
		}

		items = append(items, item)
	}

	return items, nil
}

// indexResourceTypeConsts maps resource type names to the constants that hold them.
func indexResourceTypeConsts(ix *sourceIndex) (map[string]resourceConst, error) {
	consts := map[string]resourceConst{}

	err := filepath.WalkDir(filepath.Join(ix.root, resourcesDir), func(path string, d os.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return err
		}

		if d.Name() == "testdata" {
			return filepath.SkipDir
		}

		rel, err := filepath.Rel(ix.root, path)
		if err != nil {
			return fmt.Errorf("cannot resolve %q: %w", path, err)
		}

		dir := filepath.ToSlash(rel)

		for _, c := range ix.dir(dir).consts {
			if !strings.HasSuffix(c.name, "Type") {
				continue
			}

			if _, ok := consts[c.value]; !ok {
				consts[c.value] = resourceConst{constDecl: c, dir: dir}
			}
		}

		return nil
	})

	return consts, err
}
