// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package main

import (
	"encoding"
	"encoding/json"
	"fmt"
	"go/ast"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/siderolabs/talos/pkg/machinery/config/configloader"
	_ "github.com/siderolabs/talos/pkg/machinery/config/types" // register all document kinds
)

// schemaPath is the generated JSON schema of the machine configuration.
const schemaPath = "pkg/machinery/config/schemas/config.schema.json"

// configTypesDir holds the Go packages that define configuration documents.
const configTypesDir = "pkg/machinery/config/types"

// v1alpha1ID is the ID of the legacy v1alpha1 document, which has no kind.
const v1alpha1ID = "v1alpha1"

type schemaDoc struct {
	kind       string
	apiVersion string
	def        string // "<package>.<GoType>"
	missing    bool   // registered, but not in the schema
}

// readSchemaDocuments lists the documents of the JSON schema: one per root of its oneOf.
func readSchemaDocuments(root string) ([]schemaDoc, error) {
	raw, err := os.ReadFile(filepath.Join(root, schemaPath))
	if err != nil {
		return nil, err
	}

	var schema struct {
		OneOf []struct {
			Ref string `json:"$ref"`
		} `json:"oneOf"`
		Defs map[string]struct {
			Properties map[string]struct {
				Enum []string `json:"enum"`
			} `json:"properties"`
		} `json:"$defs"`
	}

	if err := json.Unmarshal(raw, &schema); err != nil {
		return nil, fmt.Errorf("cannot parse %s: %w", schemaPath, err)
	}

	docs := make([]schemaDoc, 0, len(schema.OneOf))

	for _, ref := range schema.OneOf {
		name := strings.TrimPrefix(ref.Ref, "#/$defs/")

		def, ok := schema.Defs[name]
		if !ok {
			return nil, fmt.Errorf("%s refers to a missing definition %q", schemaPath, name)
		}

		doc := schemaDoc{def: name}

		if e := def.Properties["kind"].Enum; len(e) == 1 {
			doc.kind = e[0]
		}

		if e := def.Properties["apiVersion"].Enum; len(e) == 1 {
			doc.apiVersion = e[0]
		}

		docs = append(docs, doc)
	}

	return docs, nil
}

// registeredKinds lists the kinds passed to registry.Register in the config type
// packages, so that a document missing from the JSON schema is still listed.
func registeredKinds(ix *sourceIndex) ([]string, error) {
	var (
		kinds      []string
		unresolved []string
	)

	err := filepath.WalkDir(filepath.Join(ix.root, configTypesDir), func(path string, d os.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return err
		}

		if d.Name() == "testdata" {
			return filepath.SkipDir
		}

		rel, err := filepath.Rel(ix.root, path)
		if err != nil {
			return err
		}

		dir := ix.dir(filepath.ToSlash(rel))

		for _, f := range dir.files {
			ast.Inspect(f, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok || len(call.Args) == 0 {
					return true
				}

				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok || sel.Sel.Name != "Register" {
					return true
				}

				if x, ok := sel.X.(*ast.Ident); !ok || x.Name != "registry" {
					return true
				}

				if kind, ok := stringValue(call.Args[0]); ok {
					kinds = append(kinds, kind)

					return true
				}

				if id, ok := call.Args[0].(*ast.Ident); ok {
					for _, c := range dir.consts {
						if c.name == id.Name {
							kinds = append(kinds, c.value)

							return true
						}
					}
				}

				unresolved = append(unresolved, ix.location(ix.fset.Position(call.Pos())))

				return true
			})
		}

		return nil
	})
	if err != nil {
		return nil, err
	}

	if len(unresolved) > 0 {
		return nil, fmt.Errorf("cannot resolve the kind registered at %s", strings.Join(unresolved, ", "))
	}

	return kinds, nil
}

// collectConfig lists every machine configuration document and every field path in it.
//
// The list of documents comes from the generated JSON schema; the fields come from
// the Go types of the documents, so that fields hidden from the documentation
// (deprecated v1alpha1 fields, for example) are listed too and marked.
func collectConfig(ix *sourceIndex) (docs, fields []Item, err error) {
	schemaDocs, err := readSchemaDocuments(ix.root)
	if err != nil {
		return nil, nil, err
	}

	registered, err := registeredKinds(ix)
	if err != nil {
		return nil, nil, err
	}

	inSchema := map[string]bool{}

	for _, sd := range schemaDocs {
		if sd.kind == "" {
			inSchema[v1alpha1ID] = true
		} else {
			inSchema[sd.kind] = true
		}
	}

	isRegistered := map[string]bool{}

	// Documents that are registered but absent from the schema are accepted by the
	// loader, so they are part of the surface too; they are marked undocumented.
	for _, kind := range registered {
		isRegistered[kind] = true

		if !inSchema[kind] {
			schemaDocs = append(schemaDocs, schemaDoc{kind: kind, apiVersion: "v1alpha1", missing: true})
			inSchema[kind] = true
		}
	}

	// The registry decides what the loader accepts; a schema root with a kind
	// nobody registers describes a document that cannot be loaded.
	known := schemaDocs[:0]

	for _, sd := range schemaDocs {
		if sd.kind != "" && !isRegistered[sd.kind] {
			fmt.Fprintf(os.Stderr, "%s lists the document kind %q, but no package in %s registers it; skipping it\n", schemaPath, sd.kind, configTypesDir)

			continue
		}

		known = append(known, sd)
	}

	schemaDocs = known

	for _, sd := range schemaDocs {
		var source string

		id := sd.kind

		if sd.kind == "" || sd.kind == v1alpha1ID {
			id = v1alpha1ID
			source = "version: v1alpha1\ndebug: false\n" // the loader recognizes v1alpha1 by its top-level keys
		} else {
			source = fmt.Sprintf("apiVersion: %s\nkind: %s\n", sd.apiVersion, sd.kind)
		}

		provider, err := configloader.NewFromBytes([]byte(source), configloader.WithNoValidation())
		if err != nil {
			return nil, nil, fmt.Errorf("cannot decode an empty %s document: %w", id, err)
		}

		documents := provider.Documents()
		if len(documents) != 1 {
			return nil, nil, fmt.Errorf("decoding an empty %s document returned %d documents", id, len(documents))
		}

		t := reflect.TypeOf(documents[0])
		for t.Kind() == reflect.Pointer {
			t = t.Elem()
		}

		docItem := Item{
			ID:           "config." + id,
			Name:         id,
			APIVersion:   sd.apiVersion,
			GoType:       sd.def,
			Undocumented: sd.missing,
		}

		if sd.missing {
			docItem.GoType = filepath.Base(t.PkgPath()) + "." + baseTypeName(t.Name())

			fmt.Fprintf(os.Stderr, "the document kind %q is registered but missing from %s\n", sd.kind, schemaPath)
		}

		if dir, ok := pkgDir(t.PkgPath()); ok {
			if d, ok := ix.dir(dir).types[baseTypeName(t.Name())]; ok {
				docItem.Source = ix.location(d.pos)
				docItem.Doc = summary(d.doc)
				docItem.Deprecated = isDeprecated(d.doc)
			}
		}

		docs = append(docs, docItem)

		w := configWalker{ix: ix, prefix: docItem.ID, skipMeta: id != v1alpha1ID}
		w.walk(t, "", map[reflect.Type]bool{}, docItem.Deprecated, sd.missing)

		fields = append(fields, w.items...)
	}

	return docs, fields, nil
}

type configWalker struct {
	ix       *sourceIndex
	prefix   string
	skipMeta bool
	items    []Item
}

var (
	textUnmarshaler = reflect.TypeFor[encoding.TextUnmarshaler]()
	jsonUnmarshaler = reflect.TypeFor[json.Unmarshaler]()
)

// isLeaf reports whether a type is shown as a single value in YAML: a scalar, a type
// from outside the repository, or a type with its own unmarshaling.
func isLeaf(t reflect.Type) bool {
	if t.Kind() != reflect.Struct {
		return true
	}

	if _, ok := pkgDir(t.PkgPath()); !ok {
		return true
	}

	return hasCustomUnmarshal(t)
}

// hasCustomUnmarshal reports whether a type decodes itself, so that its Go shape
// does not tell how it looks in YAML.
func hasCustomUnmarshal(t reflect.Type) bool {
	pt := reflect.PointerTo(t)

	if _, ok := pt.MethodByName("UnmarshalYAML"); ok {
		return true
	}

	return pt.Implements(textUnmarshaler) || pt.Implements(jsonUnmarshaler)
}

func deref(t reflect.Type) reflect.Type {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}

	return t
}

// walk emits one item per YAML field of the struct type t, recursively.
//
//nolint:gocyclo
func (w *configWalker) walk(t reflect.Type, path string, seen map[reflect.Type]bool, deprecated, undocumented bool) {
	t = deref(t)
	if isLeaf(t) || seen[t] {
		return
	}

	seen[t] = true
	defer delete(seen, t)

	for i := range t.NumField() {
		sf := t.Field(i)

		tag := sf.Tag.Get("yaml")
		name, opts, _ := strings.Cut(tag, ",")

		if name == "-" {
			continue
		}

		inline := strings.Contains(","+opts+",", ",inline,") || (sf.Anonymous && tag == "")

		var d decl

		if dir, ok := pkgDir(t.PkgPath()); ok {
			d = w.ix.dir(dir).fields[baseTypeName(t.Name())+"."+sf.Name]
		}

		fieldDeprecated := deprecated || isDeprecated(d.doc)
		fieldUndocumented := undocumented || strings.Contains(d.doc, "docgen:nodoc")

		if inline {
			w.walk(sf.Type, path, seen, fieldDeprecated, fieldUndocumented)

			continue
		}

		if !sf.IsExported() {
			continue
		}

		if name == "" {
			name = strings.ToLower(sf.Name)
		}

		if w.skipMeta && path == "" && (name == "apiVersion" || name == "kind") {
			continue
		}

		fieldPath := name
		if path != "" {
			fieldPath = path + "." + name
		}

		ft := deref(sf.Type)

		w.items = append(w.items, Item{
			ID:           w.prefix + "." + fieldPath,
			Name:         fieldPath,
			Source:       w.ix.location(d.pos),
			Doc:          summary(d.doc),
			Type:         yamlKind(ft),
			Deprecated:   fieldDeprecated,
			Undocumented: fieldUndocumented,
		})

		if hasCustomUnmarshal(ft) {
			continue
		}

		// Descend into containers; a []byte is a scalar in YAML.
		for {
			switch {
			case ft.Kind() == reflect.Slice && ft.Elem().Kind() != reflect.Uint8, ft.Kind() == reflect.Array:
				fieldPath += "[]"
				ft = deref(ft.Elem())

				continue
			case ft.Kind() == reflect.Map:
				fieldPath += "{}"
				ft = deref(ft.Elem())

				continue
			}

			break
		}

		w.walk(ft, fieldPath, seen, fieldDeprecated, fieldUndocumented)
	}
}

// yamlKind describes the YAML shape of a field type.
func yamlKind(t reflect.Type) string {
	switch t.Kind() { //nolint:exhaustive
	case reflect.Slice, reflect.Array:
		if t.Elem().Kind() == reflect.Uint8 && t.Kind() == reflect.Slice {
			return "bytes"
		}

		return "list"
	case reflect.Map:
		return "map"
	case reflect.Struct:
		if isLeaf(t) {
			return "scalar"
		}

		return "object"
	case reflect.Bool:
		return "bool"
	case reflect.String:
		return "string"
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return "integer"
	case reflect.Float32, reflect.Float64:
		return "number"
	case reflect.Interface:
		return "any"
	}

	return t.Kind().String()
}
