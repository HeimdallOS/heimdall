// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package decoder

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/siderolabs/talos/pkg/machinery/config/config"
)

// Selector deletes a part of a document, or clears a list that a patch replaces.
type Selector interface {
	config.Document
	DocIdx() int
	ApplyTo(config.Document) error
}

type selector struct {
	path          []string
	parents       listParents
	docIdx        int
	docAPIVersion string
	docKind       string
	key           string
	value         string
}

func (s *selector) Kind() string           { return s.docKind }
func (s *selector) APIVersion() string     { return s.docAPIVersion }
func (s *selector) Clone() config.Document { return new(s.clone()) }
func (s *selector) DocIdx() int            { return s.docIdx }

func (s *selector) PathAsString() string { return strings.Join(s.path, ".") }

func (s *selector) clone() selector {
	return selector{
		path:          slices.Clone(s.path),
		parents:       s.parents,
		docIdx:        s.docIdx,
		docAPIVersion: s.docAPIVersion,
		docKind:       s.docKind,
		key:           s.key,
		value:         s.value,
	}
}

func (s *selector) String() string { return s.toString("") }

func (s *selector) toString(more string) string {
	var builder strings.Builder

	writeThing := func(key, val string) {
		if val != "" {
			if builder.Len() > 1 {
				builder.WriteString(", ")
			}

			builder.WriteString(key)
			builder.WriteRune(':')
			builder.WriteString(val)
		}
	}

	builder.WriteRune('{')
	writeThing("path", s.PathAsString())
	writeThing("apiVersion", s.docAPIVersion)
	writeThing("kind", s.docKind)
	writeThing("key", s.key)
	writeThing("value", s.value)
	writeThing("idx", strconv.Itoa(s.docIdx))

	if more != "" {
		builder.WriteString(", ")
		builder.WriteString(more)
	}

	builder.WriteRune('}')

	return builder.String()
}

// ErrZeroedDocument is returned when the document is empty after applying the delete selector.
var ErrZeroedDocument = errors.New("document is empty now")

// ApplyTo applies the delete selector to the given document.
func (s *selector) ApplyTo(doc config.Document) error {
	if err := s.applyTo(doc); err != nil {
		return fmt.Errorf("%s: path '%s' in document '%s/%s': %w", s.operation(), s.PathAsString(), doc.APIVersion(), doc.Kind(), err)
	}

	return nil
}

func (s *selector) applyTo(doc config.Document) error {
	if s.docKind != doc.Kind() || s.docAPIVersion != doc.APIVersion() {
		return fmt.Errorf(
			"incorrect document type for %s/%s",
			s.docAPIVersion,
			s.docKind,
		)
	}

	val := reflect.ValueOf(doc)

	if val.Kind() != reflect.Pointer {
		return fmt.Errorf("document type is not a pointer")
	}

	if len(s.path) == 0 {
		if doc.Kind() == "" {
			return errors.New("can't delete the root of the legacy document")
		}

		return ErrZeroedDocument
	}

	err := s.deleteForPath(val.Elem(), s.path)

	if s.parents != nil {
		// the merge that follows a replacement creates a missing parent
		if errors.Is(err, ErrLookupFailed) {
			return nil
		}

		return err
	}

	if err != nil {
		return fmt.Errorf("failed to delete path '%s': %w", s.PathAsString(), err)
	}

	return nil
}

var searchForType = reflect.TypeFor[string]()

// ErrLookupFailed is returned when the lookup failed.
var ErrLookupFailed = errors.New("lookup failed")

//nolint:gocyclo,cyclop
func (s *selector) deleteForPath(val reflect.Value, path []string) error {
	if len(path) == 0 {
		return errors.New("path is empty")
	}

	if val.Kind() == reflect.Pointer || val.Kind() == reflect.Interface {
		if val.IsNil() {
			return ErrLookupFailed
		}

		return s.deleteForPath(val.Elem(), path)
	}

	searchFor := path[0]
	path = path[1:]
	valType := val.Type()

	switch val.Kind() { //nolint:exhaustive
	case reflect.Struct:
		// Lookup using yaml tag
		for i := range val.NumField() {
			structField := valType.Field(i)

			yamlTagRaw, ok := structField.Tag.Lookup("yaml")
			if !ok {
				continue
			}

			yamlTags := strings.Split(yamlTagRaw, ",")
			if yamlTags[0] == searchFor {
				if len(path) == 0 {
					val.Field(i).SetZero()

					return nil
				}

				return s.deleteForPath(val.Field(i), path)
			}

			// if there is an embedded struct, descend into it
			if len(yamlTags) > 1 && yamlTags[0] == "" && yamlTags[1] == "inline" {
				err := s.deleteForPath(val.Field(i), append([]string{searchFor}, path...))
				if err == nil {
					// value found & deleted
					return nil
				}

				// ignore lookup failed errors, we can continue with other fields
				if !errors.Is(err, ErrLookupFailed) {
					return err
				}
			}
		}
	case reflect.Map:
		if val.IsNil() {
			break
		}

		keyType := valType.Key()

		// Try assingable and convertible types for key search
		if searchForType.AssignableTo(keyType) || searchForType.ConvertibleTo(keyType) {
			searchForVal := reflect.ValueOf(searchFor)

			if searchForType != keyType {
				searchForVal = searchForVal.Convert(keyType)
			}

			if idx := val.MapIndex(searchForVal); idx.IsValid() {
				if len(path) == 0 {
					val.SetMapIndex(searchForVal, reflect.Value{})

					return nil
				}

				return s.deleteForPath(idx, path)
			}
		}
	case reflect.Slice:
		if s.parents != nil {
			return s.clearNestedList(val, path)
		}

		return deleteStructFrom(val, searchFor, path, s.key, s.value)
	}

	return ErrLookupFailed
}

//nolint:gocyclo
func deleteStructFrom(searchIn reflect.Value, searchFor string, path []string, key, value string) error {
	switch {
	case len(path) != 0:
		return errors.New("searching for complex paths in slices is not supported")
	case searchFor == "":
		return errors.New("searching for '' in a slice is not supported")
	case searchFor[0] != '[':
		return errors.New("searching for non-integer keys in slices is not supported")
	case searchIn.Kind() != reflect.Slice:
		return errors.New("searching for a key in a non-slice")
	}

	for i := 0; i < searchIn.Len(); i++ { //nolint:intrange
		elem := searchIn.Index(i)

		for elem.Kind() == reflect.Pointer {
			elem = elem.Elem()
		}

		if elem.Kind() != reflect.Struct && elem.Kind() != reflect.Map {
			continue
		}

		elemType := elem.Type()

		if elem.Kind() == reflect.Struct {
			for j := range elemType.NumField() {
				structField := elemType.Field(j)

				yamlTagRaw, ok := structField.Tag.Lookup("yaml")
				if !ok {
					continue
				}

				yamlTags := strings.Split(yamlTagRaw, ",")
				if yamlTags[0] != key {
					continue
				}

				fieldVal := elem.Field(j)
				fieldStr := fieldVal.String()

				// if the field value implements Stringer, use it for comparison instead of the default string conversion
				if fieldVal.CanInterface() {
					if stringer, ok := reflect.TypeAssert[fmt.Stringer](fieldVal); ok {
						fieldStr = stringer.String()
					}
				}

				if fieldStr != value {
					continue
				}

				searchIn.Set(reflect.AppendSlice(searchIn.Slice(0, i), searchIn.Slice(i+1, searchIn.Len())))

				return nil
			}
		} else {
			continue
		}
	}

	return ErrLookupFailed
}

type namedSelector struct {
	selector

	name string
}

func (n *namedSelector) Name() string   { return n.name }
func (n *namedSelector) String() string { return n.toString("name:" + n.name) }
func (n *namedSelector) Clone() config.Document {
	return &namedSelector{selector: n.selector.clone(), name: n.name}
}

// ApplyTo applies the delete selector to the given document.
func (n *namedSelector) ApplyTo(doc config.Document) error {
	if err := n.applyTo(doc); err != nil {
		return fmt.Errorf("named %s: document %s/%s: %w", n.operation(), doc.APIVersion(), doc.Kind(), err)
	}

	return nil
}

func (n *namedSelector) applyTo(doc config.Document) error {
	namedDoc, ok := doc.(config.NamedDocument)
	if !ok {
		return errors.New("not a named document, expected " + n.name)
	}

	if n.name != namedDoc.Name() {
		return fmt.Errorf("name mismatch, expected %s, got %s", n.name, namedDoc.Name())
	}

	return n.selector.applyTo(doc)
}
