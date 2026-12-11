// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package main

import (
	"fmt"
	"go/ast"
	"path"
	"strconv"
	"strings"
)

const (
	// controllersDir holds the controllers of machined, one directory per area.
	controllersDir = "internal/app/machined/pkg/controllers"
	// controllerRegistrationDir and controllerRegistrationFile register the controllers with the runtime.
	controllerRegistrationDir  = "internal/app/machined/pkg/runtime/v1alpha2"
	controllerRegistrationFile = "v1alpha2_controller.go"
)

// collectControllers lists every controller that machined registers.
//
// The list comes from the controller slices in the registration file, which name
// each controller either by its type (&network.LinkStatusController{}) or by its
// constructor (network.NewLinkMergeController()). The controller name is the one
// returned by its Name method or set in its settings; constructors that compute
// the name at run time get a name derived from the constructor.
func collectControllers(ix *sourceIndex) ([]Item, error) {
	reg := ix.dir(controllerRegistrationDir)

	var file *ast.File

	for _, f := range reg.files {
		if path.Base(ix.fset.Position(f.Pos()).Filename) == controllerRegistrationFile {
			file = f
		}
	}

	if file == nil {
		return nil, fmt.Errorf("cannot find %s/%s", controllerRegistrationDir, controllerRegistrationFile)
	}

	imports := map[string]string{}

	for _, imp := range file.Imports {
		p, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			continue
		}

		alias := path.Base(p)
		if imp.Name != nil {
			alias = imp.Name.Name
		}

		imports[alias] = p
	}

	var (
		items []Item
		index = map[string]int{}
	)

	ast.Inspect(file, func(n ast.Node) bool {
		lit, ok := n.(*ast.CompositeLit)
		if !ok {
			return true
		}

		arr, ok := lit.Type.(*ast.ArrayType)
		if !ok {
			return true
		}

		if sel, ok := arr.Elt.(*ast.SelectorExpr); !ok || (sel.Sel.Name != "Controller" && sel.Sel.Name != "QController") {
			return true
		}

		for _, elt := range lit.Elts {
			item, ok := ix.resolveController(elt, imports)
			if !ok {
				continue
			}

			if i, ok := index[item.ID]; ok {
				items[i].Instances++

				continue
			}

			index[item.ID] = len(items)
			items = append(items, item)
		}

		return false
	})

	if len(items) == 0 {
		return nil, fmt.Errorf("no controllers found in %s/%s", controllerRegistrationDir, controllerRegistrationFile)
	}

	for i := range items {
		if items[i].Instances == 1 {
			items[i].Instances = 0
		}
	}

	return items, nil
}

// resolveController turns one element of a controller slice into an inventory item.
func (ix *sourceIndex) resolveController(elt ast.Expr, imports map[string]string) (Item, bool) {
	pkgAlias, ident, isCtor := controllerRef(elt)
	if pkgAlias == "" {
		return Item{}, false
	}

	dir, ok := pkgDir(imports[pkgAlias])
	if !ok {
		return Item{}, false
	}

	d := ix.dir(dir)
	pkgName := path.Base(dir)
	area := strings.TrimPrefix(strings.TrimPrefix(dir, controllersDir), "/")

	var (
		typeName string
		fn       *ast.FuncDecl
		name     string
	)

	if isCtor {
		if f, ok := d.funcs[ident]; ok {
			fn, _ = f.node.(*ast.FuncDecl) //nolint:errcheck

			if fn.Type.Results != nil && len(fn.Type.Results.List) > 0 {
				if _, isSel := deStar(fn.Type.Results.List[0].Type).(*ast.SelectorExpr); !isSel {
					typeName = receiverName(fn.Type.Results.List[0].Type)
				}
			}
		}
	} else {
		typeName = ident
	}

	if typeName != "" {
		name = ix.nameMethodValue(d, typeName)
	}

	if name == "" && fn != nil {
		name = settingsName(fn)
	}

	if name == "" {
		base := typeName
		if base == "" || isCtor {
			base = strings.TrimPrefix(ident, "New")
		}

		name = pkgName + "." + base
	}

	item := Item{
		ID:        "controller." + name,
		Name:      name,
		Area:      area,
		Instances: 1,
	}

	if t, ok := d.types[typeName]; ok && typeName != "" {
		item.GoType = pkgName + "." + typeName
		item.Source = ix.location(t.pos)
		item.Doc = summary(t.doc)
	} else if fn != nil {
		item.GoType = pkgName + "." + ident
		item.Source = ix.location(ix.fset.Position(fn.Pos()))
		item.Doc = summary(fn.Doc.Text())
	}

	return item, true
}

// controllerRef returns the package alias and identifier of &pkg.Type{...},
// pkg.Type{...}, pkg.NewType(...) or pkg.NewType[T](...).
func controllerRef(expr ast.Expr) (pkgAlias, ident string, isCtor bool) {
	switch e := expr.(type) {
	case *ast.UnaryExpr:
		return controllerRef(e.X)
	case *ast.CompositeLit:
		p, i := selector(e.Type)

		return p, i, false
	case *ast.CallExpr:
		p, i := selector(e.Fun)

		return p, i, true
	}

	return "", "", false
}

func selector(expr ast.Expr) (pkgAlias, ident string) {
	switch e := expr.(type) {
	case *ast.IndexExpr:
		return selector(e.X)
	case *ast.IndexListExpr:
		return selector(e.X)
	case *ast.SelectorExpr:
		if x, ok := e.X.(*ast.Ident); ok {
			return x.Name, e.Sel.Name
		}
	}

	return "", ""
}

func deStar(expr ast.Expr) ast.Expr {
	if s, ok := expr.(*ast.StarExpr); ok {
		return s.X
	}

	return expr
}

// nameMethodValue returns the string a type's Name method returns, when it is a
// literal or a constant of the same package.
func (ix *sourceIndex) nameMethodValue(d *dirIndex, typeName string) string {
	m, ok := d.methods[typeName+".Name"]
	if !ok {
		return ""
	}

	fn, ok := m.node.(*ast.FuncDecl)
	if !ok || fn.Body == nil {
		return ""
	}

	for _, stmt := range fn.Body.List {
		ret, ok := stmt.(*ast.ReturnStmt)
		if !ok || len(ret.Results) != 1 {
			continue
		}

		if s, ok := stringValue(ret.Results[0]); ok {
			return s
		}

		if id, ok := ret.Results[0].(*ast.Ident); ok {
			for _, c := range d.consts {
				if c.name == id.Name {
					return c.value
				}
			}
		}
	}

	return ""
}

// settingsName finds Name: "..." in the body of a constructor, as set in the
// settings of a transform controller.
func settingsName(fn *ast.FuncDecl) string {
	var name string

	ast.Inspect(fn, func(n ast.Node) bool {
		if name != "" {
			return false
		}

		kv, ok := n.(*ast.KeyValueExpr)
		if !ok {
			return true
		}

		if key, ok := kv.Key.(*ast.Ident); ok && key.Name == "Name" {
			if s, ok := stringValue(kv.Value); ok {
				name = s
			}
		}

		return true
	})

	return name
}
