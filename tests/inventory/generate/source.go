// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// modulePrefix is the import path prefix of the repository; packages under it are
// found in the repository by stripping the prefix.
const modulePrefix = "github.com/siderolabs/talos/"

// decl is the location and doc comment of a declaration.
type decl struct {
	pos  token.Position
	doc  string
	node ast.Node
}

// constDecl is a constant with a string value.
type constDecl struct {
	decl

	name  string
	value string
}

// dirIndex holds the declarations of one package directory.
type dirIndex struct {
	files   []*ast.File
	types   map[string]decl // TypeName
	fields  map[string]decl // TypeName.FieldName
	funcs   map[string]decl // FuncName
	methods map[string]decl // TypeName.MethodName
	consts  []constDecl
}

// sourceIndex parses package directories on demand and indexes their declarations.
type sourceIndex struct {
	root string
	fset *token.FileSet
	dirs map[string]*dirIndex
}

func newSourceIndex(root string) *sourceIndex {
	return &sourceIndex{
		root: root,
		fset: token.NewFileSet(),
		dirs: map[string]*dirIndex{},
	}
}

// pkgDir returns the repository-relative directory of an import path, or false if
// the package is not part of the repository.
func pkgDir(pkgPath string) (string, bool) {
	rel, ok := strings.CutPrefix(pkgPath, modulePrefix)
	if !ok {
		return "", false
	}

	return rel, true
}

// relPath turns a file name into a path relative to the repository root.
func (ix *sourceIndex) relPath(file string) string {
	if rel, err := filepath.Rel(ix.root, file); err == nil && !strings.HasPrefix(rel, "..") {
		return filepath.ToSlash(rel)
	}

	// Binaries built with -trimpath report module-relative paths.
	if rel, ok := strings.CutPrefix(filepath.ToSlash(file), modulePrefix); ok {
		return rel
	}

	return filepath.ToSlash(file)
}

// location formats a position as path:line.
func (ix *sourceIndex) location(pos token.Position) string {
	if !pos.IsValid() {
		return ""
	}

	return ix.relPath(pos.Filename) + ":" + strconv.Itoa(pos.Line)
}

// dir parses all non-test Go files of a repository-relative directory.
func (ix *sourceIndex) dir(rel string) *dirIndex {
	if d, ok := ix.dirs[rel]; ok {
		return d
	}

	d := &dirIndex{
		types:   map[string]decl{},
		fields:  map[string]decl{},
		funcs:   map[string]decl{},
		methods: map[string]decl{},
	}
	ix.dirs[rel] = d

	entries, err := os.ReadDir(filepath.Join(ix.root, rel))
	if err != nil {
		return d
	}

	names := make([]string, 0, len(entries))

	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}

		names = append(names, e.Name())
	}

	sort.Strings(names)

	for _, name := range names {
		f, err := parser.ParseFile(ix.fset, filepath.Join(ix.root, rel, name), nil, parser.ParseComments)
		if err != nil {
			continue
		}

		d.files = append(d.files, f)
		ix.indexFile(d, f)
	}

	return d
}

// walkPackageDirs calls fn for every package directory under the repository-relative
// directory base, skipping testdata.
func (ix *sourceIndex) walkPackageDirs(base string, fn func(rel string, dir *dirIndex)) error {
	err := filepath.WalkDir(filepath.Join(ix.root, base), func(path string, d os.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return err
		}

		if d.Name() == "testdata" {
			return filepath.SkipDir
		}

		rel, err := filepath.Rel(ix.root, path)
		if err != nil {
			return fmt.Errorf("resolving %q: %w", path, err)
		}

		rel = filepath.ToSlash(rel)
		fn(rel, ix.dir(rel))

		return nil
	})
	if err != nil {
		return fmt.Errorf("walking %s: %w", base, err)
	}

	return nil
}

// constValue returns the string value of a package-level constant of the directory.
func (d *dirIndex) constValue(name string) (string, bool) {
	for _, c := range d.consts {
		if c.name == name {
			return c.value, true
		}
	}

	return "", false
}

func (ix *sourceIndex) indexFile(d *dirIndex, f *ast.File) {
	for _, n := range f.Decls {
		switch n := n.(type) {
		case *ast.FuncDecl:
			ix.indexFunc(d, n)
		case *ast.GenDecl:
			ix.indexGenDecl(d, n)
		}
	}
}

func (ix *sourceIndex) indexFunc(d *dirIndex, n *ast.FuncDecl) {
	dc := decl{pos: ix.fset.Position(n.Pos()), doc: n.Doc.Text(), node: n}

	if n.Recv == nil || len(n.Recv.List) == 0 {
		setOnce(d.funcs, n.Name.Name, dc)

		return
	}

	if recv := receiverName(n.Recv.List[0].Type); recv != "" {
		setOnce(d.methods, recv+"."+n.Name.Name, dc)
	}
}

func (ix *sourceIndex) indexGenDecl(d *dirIndex, n *ast.GenDecl) {
	for _, spec := range n.Specs {
		switch spec := spec.(type) {
		case *ast.TypeSpec:
			ix.indexTypeSpec(d, n, spec)
		case *ast.ValueSpec:
			if n.Tok == token.CONST {
				ix.indexConstSpec(d, n, spec)
			}
		}
	}
}

// indexTypeSpec records a type and, for a struct, each of its fields.
func (ix *sourceIndex) indexTypeSpec(d *dirIndex, n *ast.GenDecl, spec *ast.TypeSpec) {
	setOnce(d.types, spec.Name.Name, decl{pos: ix.fset.Position(spec.Pos()), doc: specDoc(spec.Doc, n), node: spec})

	st, ok := spec.Type.(*ast.StructType)
	if !ok {
		return
	}

	for _, field := range st.Fields.List {
		fdoc := field.Doc.Text()
		if fdoc == "" {
			fdoc = field.Comment.Text()
		}

		for _, name := range fieldNames(field) {
			setOnce(d.fields, spec.Name.Name+"."+name, decl{pos: ix.fset.Position(field.Pos()), doc: fdoc, node: field})
		}
	}
}

// indexConstSpec records the constants of a spec that have a string value.
func (ix *sourceIndex) indexConstSpec(d *dirIndex, n *ast.GenDecl, spec *ast.ValueSpec) {
	doc := specDoc(spec.Doc, n)

	for i, name := range spec.Names {
		if i >= len(spec.Values) {
			continue
		}

		value, ok := stringValue(spec.Values[i])
		if !ok {
			continue
		}

		d.consts = append(d.consts, constDecl{
			decl:  decl{pos: ix.fset.Position(name.Pos()), doc: doc, node: spec},
			name:  name.Name,
			value: value,
		})
	}
}

// specDoc returns the doc comment of a spec or, when the spec has none, the comment of
// the declaration that holds it: a lone "type Foo struct" carries its comment on the
// declaration, not on the spec.
func specDoc(doc *ast.CommentGroup, n *ast.GenDecl) string {
	if doc == nil {
		doc = n.Doc
	}

	return doc.Text()
}

// fieldNames returns the names a struct field is known by; an embedded field is
// known by its type name.
func fieldNames(field *ast.Field) []string {
	if len(field.Names) > 0 {
		names := make([]string, 0, len(field.Names))
		for _, n := range field.Names {
			names = append(names, n.Name)
		}

		return names
	}

	if name := receiverName(field.Type); name != "" {
		return []string{name}
	}

	return nil
}

// receiverName returns the base type name of a receiver or embedded field expression.
func receiverName(expr ast.Expr) string {
	switch e := expr.(type) {
	case *ast.StarExpr:
		return receiverName(e.X)
	case *ast.Ident:
		return e.Name
	case *ast.SelectorExpr:
		return e.Sel.Name
	case *ast.IndexExpr:
		return receiverName(e.X)
	case *ast.IndexListExpr:
		return receiverName(e.X)
	}

	return ""
}

// stringValue returns the value of a string literal, or of a conversion such as
// resource.Type("...") applied to one.
func stringValue(expr ast.Expr) (string, bool) {
	switch e := expr.(type) {
	case *ast.BasicLit:
		if e.Kind != token.STRING {
			return "", false
		}

		s, err := strconv.Unquote(e.Value)

		return s, err == nil
	case *ast.CallExpr:
		if len(e.Args) == 1 {
			return stringValue(e.Args[0])
		}
	}

	return "", false
}

func setOnce(m map[string]decl, key string, d decl) {
	if _, ok := m[key]; !ok {
		m[key] = d
	}
}

// baseTypeName strips type parameters from a reflect type name.
func baseTypeName(name string) string {
	if i := strings.IndexByte(name, '['); i >= 0 {
		return name[:i]
	}

	return name
}

// summary turns a Go doc comment into a one-paragraph description.
//
// Config types use a YAML-like comment format with a "description:" block; when
// one is present, only that block is used. Directives such as docgen:nodoc and
// nolint are dropped.
func summary(text string) string {
	lines := strings.Split(text, "\n")

	if block, ok := descriptionBlock(lines); ok {
		lines = block
	}

	var para []string

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)

		switch {
		case strings.HasPrefix(trimmed, "docgen:"), strings.HasPrefix(trimmed, "nolint"),
			strings.HasPrefix(trimmed, "examples:"), strings.HasPrefix(trimmed, "alias:"),
			strings.HasPrefix(trimmed, "schemaRoot:"), strings.HasPrefix(trimmed, "schemaMeta:"):
			continue
		case trimmed == "":
			if len(para) > 0 {
				return strings.Join(para, " ")
			}

			continue
		}

		para = append(para, trimmed)
	}

	return strings.Join(para, " ")
}

// descriptionBlock extracts the indented block that follows a "description:" line.
func descriptionBlock(lines []string) ([]string, bool) {
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)

		rest, ok := strings.CutPrefix(trimmed, "description:")
		if !ok {
			continue
		}

		indent := len(line) - len(strings.TrimLeft(line, " \t"))

		var block []string

		if rest = strings.TrimSpace(rest); rest != "" && rest != "|" && rest != ">" {
			block = append(block, rest)
		}

		for _, next := range lines[i+1:] {
			if strings.TrimSpace(next) != "" && len(next)-len(strings.TrimLeft(next, " \t")) <= indent {
				break
			}

			block = append(block, next)
		}

		return block, true
	}

	return nil, false
}

// isDeprecated reports whether a doc comment marks the declaration as deprecated.
func isDeprecated(doc string) bool {
	return strings.Contains(doc, "Deprecated:")
}
