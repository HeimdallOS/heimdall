// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package nodeapi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/util/jsonpath"
)

// wantsTable reports whether the client asked for a Table, which is what kubectl get asks for.
func wantsTable(r *http.Request) bool {
	for _, accept := range r.Header.Values("Accept") {
		for part := range strings.SplitSeq(accept, ",") {
			if strings.Contains(part, "as=Table") && strings.Contains(part, "g=meta.k8s.io") {
				return true
			}
		}
	}

	return false
}

// table renders objects of kind k as the Table kubectl prints.
func table(k *kind, items []object) (*metav1.Table, error) {
	t := &metav1.Table{
		APIVersion: "meta.k8s.io/v1",
		Kind:       "Table",
		ColumnDefinitions: []metav1.TableColumnDefinition{
			{Name: "Name", Type: "string", Format: "name", Description: "Name of the object: the node name, a dot and the ID on the node"},
			{Name: "Node", Type: "string", Description: "The node the object belongs to"},
		},
		Rows: make([]metav1.TableRow, 0, len(items)),
	}

	if k.NodeColumn != "" {
		t.ColumnDefinitions[1].Description = k.NodeColumn
	}

	parsers := make([]*jsonpath.JSONPath, 0, len(k.Columns))

	for _, c := range k.Columns {
		p := jsonpath.New(c.Name).AllowMissingKeys(true)

		if err := p.Parse(c.JSONPath); err != nil {
			return nil, fmt.Errorf("column %q of %s has an invalid JSONPath %q: %w", c.Name, k.Plural, c.JSONPath, err)
		}

		parsers = append(parsers, p)

		t.ColumnDefinitions = append(t.ColumnDefinitions, metav1.TableColumnDefinition{
			Name:     c.Name,
			Type:     "string",
			Priority: c.Priority,
		})
	}

	for _, item := range items {
		cells := []any{nameOf(item), nodeOf(item)}

		for i, c := range k.Columns {
			var target any = item

			if c.OnSpec {
				target = item["spec"]
			}

			cells = append(cells, cell(parsers[i], target))
		}

		raw, err := json.Marshal(partialMetadata(item))
		if err != nil {
			return nil, fmt.Errorf("encoding the metadata of a table row: %w", err)
		}

		t.Rows = append(t.Rows, metav1.TableRow{Cells: cells, Object: runtime.RawExtension{Raw: raw}})
	}

	return t, nil
}

// cell evaluates one column; a value that is missing or cannot be printed leaves the cell empty.
func cell(p *jsonpath.JSONPath, target any) string {
	if target == nil {
		return ""
	}

	var buf bytes.Buffer

	if err := p.Execute(&buf, target); err != nil {
		return ""
	}

	return buf.String()
}

// partialMetadata is the object as a Table row carries it: its metadata only.
func partialMetadata(item object) object {
	return object{
		"apiVersion":  "meta.k8s.io/v1",
		"kind":        "PartialObjectMetadata",
		fieldMetadata: item[fieldMetadata],
	}
}
