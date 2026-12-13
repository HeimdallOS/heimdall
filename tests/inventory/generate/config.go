// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package main

import (
	"cmp"
	"encoding"
	"encoding/json"
	"fmt"
	"go/ast"
	"os"
	"path/filepath"
	"reflect"
	"slices"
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
		return nil, fmt.Errorf("reading the configuration schema: %w", err)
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
	var kinds, unresolved []string

	err := ix.walkPackageDirs(configTypesDir, func(_ string, dir *dirIndex) {
		for _, call := range registryRegisterCalls(dir) {
			if kind, ok := registeredKind(dir, call); ok {
				kinds = append(kinds, kind)
			} else {
				unresolved = append(unresolved, ix.location(ix.fset.Position(call.Pos())))
			}
		}
	})
	if err != nil {
		return nil, err
	}

	if len(unresolved) > 0 {
		return nil, fmt.Errorf("cannot resolve the kind registered at %s", strings.Join(unresolved, ", "))
	}

	return kinds, nil
}

// registryRegisterCalls finds the calls to registry.Register(kind, ...) in a package.
func registryRegisterCalls(dir *dirIndex) []*ast.CallExpr {
	var calls []*ast.CallExpr

	for _, f := range dir.files {
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) == 0 {
				return true
			}

			if pkg, fn := selector(call.Fun); pkg == "registry" && fn == "Register" {
				calls = append(calls, call)
			}

			return true
		})
	}

	return calls
}

// registeredKind returns the kind a registry.Register call registers, when it is a
// string literal or a constant of the same package.
func registeredKind(dir *dirIndex, call *ast.CallExpr) (string, bool) {
	if kind, ok := stringValue(call.Args[0]); ok {
		return kind, true
	}

	if id, ok := call.Args[0].(*ast.Ident); ok {
		return dir.constValue(id.Name)
	}

	return "", false
}

// collectConfig lists every machine configuration document and every field path in it.
//
// The list of documents comes from the generated JSON schema; the fields come from
// the Go types of the documents, so that fields hidden from the documentation
// (deprecated v1alpha1 fields, for example) are listed too and marked.
func collectConfig(ix *sourceIndex) (docs, fields []Item, err error) {
	schemaDocs, err := loadableDocuments(ix)
	if err != nil {
		return nil, nil, err
	}

	for _, sd := range schemaDocs {
		docItem, t, err := describeDocument(ix, sd)
		if err != nil {
			return nil, nil, err
		}

		docs = append(docs, docItem)

		w := configWalker{ix: ix, prefix: docItem.ID, skipMeta: docItem.Name != v1alpha1ID}
		w.walk(t, "", map[reflect.Type]bool{}, docItem.Deprecated, sd.missing)

		fields = append(fields, w.items...)
	}

	return docs, fields, nil
}

// loadableDocuments lists the documents that the configuration loader accepts.
//
// The registry decides what the loader accepts. A document that is registered but
// absent from the schema is part of the surface too, so it is added and marked
// undocumented; a schema root with a kind nobody registers describes a document
// that cannot be loaded, so it is dropped.
func loadableDocuments(ix *sourceIndex) ([]schemaDoc, error) {
	schemaDocs, err := readSchemaDocuments(ix.root)
	if err != nil {
		return nil, err
	}

	registered, err := registeredKinds(ix)
	if err != nil {
		return nil, err
	}

	inSchema := map[string]bool{}

	for _, sd := range schemaDocs {
		inSchema[cmp.Or(sd.kind, v1alpha1ID)] = true
	}

	isRegistered := map[string]bool{}

	available := configloader.RegisteredKinds()

	for _, kind := range registered {
		if !slices.Contains(available, kind) {
			continue
		}

		isRegistered[kind] = true

		if !inSchema[kind] {
			schemaDocs = append(schemaDocs, schemaDoc{kind: kind, apiVersion: "v1alpha1", missing: true})
			inSchema[kind] = true
		}
	}

	return slices.DeleteFunc(schemaDocs, func(sd schemaDoc) bool {
		if sd.kind == "" || isRegistered[sd.kind] {
			return false
		}

		fmt.Fprintf(os.Stderr, "%s lists the document kind %q, but no package in %s registers it; skipping it\n", schemaPath, sd.kind, configTypesDir)

		return true
	}), nil
}

// describeDocument returns the inventory item of a document and its Go type, which
// it finds by decoding an empty document of that kind.
func describeDocument(ix *sourceIndex, sd schemaDoc) (Item, reflect.Type, error) {
	id, t, err := documentType(sd)
	if err != nil {
		return Item{}, nil, err
	}

	item := Item{
		ID:           "config." + id,
		Name:         id,
		APIVersion:   sd.apiVersion,
		GoType:       sd.def,
		Undocumented: sd.missing,
	}

	if sd.missing {
		item.GoType = filepath.Base(t.PkgPath()) + "." + baseTypeName(t.Name())

		fmt.Fprintf(os.Stderr, "the document kind %q is registered but missing from %s\n", sd.kind, schemaPath)
	}

	if dir, ok := pkgDir(t.PkgPath()); ok {
		if d, ok := ix.dir(dir).types[baseTypeName(t.Name())]; ok {
			item.Source = ix.location(d.pos)
			item.Doc = summary(d.doc)
			item.Deprecated = isDeprecated(d.doc)
		}
	}

	return item, t, nil
}

// documentType decodes an empty document of the schema entry and returns the
// document ID and the Go type the loader decodes it into.
func documentType(sd schemaDoc) (string, reflect.Type, error) {
	id := sd.kind
	source := fmt.Sprintf("apiVersion: %s\nkind: %s\n", sd.apiVersion, sd.kind)

	if sd.kind == "" || sd.kind == v1alpha1ID {
		id = v1alpha1ID
		source = "version: v1alpha1\ndebug: false\n" // the loader recognizes v1alpha1 by its top-level keys
	}

	provider, err := configloader.NewFromBytes([]byte(source), configloader.WithNoValidation())
	if err != nil {
		return "", nil, fmt.Errorf("cannot decode an empty %s document: %w", id, err)
	}

	documents := provider.Documents()
	if len(documents) != 1 {
		return "", nil, fmt.Errorf("decoding an empty %s document returned %d documents", id, len(documents))
	}

	return id, deref(reflect.TypeOf(documents[0])), nil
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
func (w *configWalker) walk(t reflect.Type, path string, seen map[reflect.Type]bool, deprecated, undocumented bool) {
	t = deref(t)
	if isLeaf(t) || seen[t] {
		return
	}

	seen[t] = true
	defer delete(seen, t)

	for i := range t.NumField() {
		w.walkField(t, t.Field(i), path, seen, deprecated, undocumented)
	}
}

// walkField emits the item of one struct field and descends into its type. An
// inline field adds its fields to the parent instead.
func (w *configWalker) walkField(t reflect.Type, sf reflect.StructField, path string, seen map[reflect.Type]bool, deprecated, undocumented bool) {
	name, inline, ok := yamlName(sf)
	if !ok {
		return
	}

	d := w.fieldDecl(t, sf)
	deprecated = deprecated || isDeprecated(d.doc)
	undocumented = undocumented || strings.Contains(d.doc, "docgen:nodoc")

	if inline {
		w.walk(sf.Type, path, seen, deprecated, undocumented)

		return
	}

	if !sf.IsExported() {
		return
	}

	if w.skipMeta && path == "" && (name == "apiVersion" || name == "kind") {
		return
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
		Deprecated:   deprecated,
		Undocumented: undocumented,
	})

	if hasCustomUnmarshal(ft) {
		return
	}

	ft, fieldPath = elementType(ft, fieldPath)
	w.walk(ft, fieldPath, seen, deprecated, undocumented)
}

// yamlName returns the YAML key of a struct field and whether the field is inlined
// into its parent. It returns false for a field that YAML skips.
func yamlName(sf reflect.StructField) (name string, inline, ok bool) {
	tag := sf.Tag.Get("yaml")
	name, opts, _ := strings.Cut(tag, ",")

	if name == "-" {
		return "", false, false
	}

	inline = strings.Contains(","+opts+",", ",inline,") || (sf.Anonymous && tag == "")

	return cmp.Or(name, strings.ToLower(sf.Name)), inline, true
}

// fieldDecl returns the source declaration of a field of the struct type t, when t
// is declared in the repository.
func (w *configWalker) fieldDecl(t reflect.Type, sf reflect.StructField) decl {
	dir, ok := pkgDir(t.PkgPath())
	if !ok {
		return decl{}
	}

	return w.ix.dir(dir).fields[baseTypeName(t.Name())+"."+sf.Name]
}

// elementType descends through lists and maps to the type of their elements and
// marks each level in the path, as items[] or labels{}. A []byte is a scalar in YAML.
func elementType(t reflect.Type, path string) (reflect.Type, string) {
	for {
		switch {
		case t.Kind() == reflect.Slice && t.Elem().Kind() != reflect.Uint8, t.Kind() == reflect.Array:
			path += "[]"
		case t.Kind() == reflect.Map:
			path += "{}"
		default:
			return t, path
		}

		t = deref(t.Elem())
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
