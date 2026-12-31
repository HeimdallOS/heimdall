// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package decoder

import (
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v4"

	"github.com/siderolabs/talos/pkg/machinery/config/config"
	"github.com/siderolabs/talos/pkg/machinery/config/types/v1alpha1"
)

// listParents records the patch items for keyed lists along a replacement path.
// A nil entry denotes a mapping key. An item index in the patch is never an
// index into the base configuration.
type listParents []*yaml.Node

func appendReplacements(root *yaml.Node, docs []config.Document, idx int) ([]config.Document, error) {
	if root.Kind != yaml.MappingNode {
		return docs, nil
	}

	// Clear each selected field on the cloned base before normal typed merging.
	// This also handles lists with custom Merge methods and empty replacements.
	err := walkLists(root, listPlace{}, func(place listPlace) {
		docs = append(docs, newSelector(place.path, root, idx, "", "", slices.Clone(place.parents)))
	})
	if err != nil {
		return nil, err
	}

	return docs, rejectLeftMarkers(root, map[*yaml.Node]struct{}{})
}

// listPlace is where walkLists is in the patch.
type listPlace struct {
	path    []string
	parents listParents
	// replaced is set inside a list that is replaced as a whole.
	replaced bool
	// shared is set inside a node that YAML aliases or merge keys can repeat in other places.
	shared bool
}

func (p listPlace) enter(key string, item *yaml.Node) listPlace {
	p.path = append(p.path, key)
	p.parents = append(p.parents, item)
	p.shared = p.shared || key == "<<"

	return p
}

func walkLists(node *yaml.Node, place listPlace, replace func(listPlace)) error {
	place.shared = place.shared || node.Anchor != ""

	switch node.Kind {
	case yaml.MappingNode:
		for i := 0; i < len(node.Content); i += 2 {
			if err := walkLists(node.Content[i+1], place.enter(node.Content[i].Value, nil), replace); err != nil {
				return err
			}
		}
	case yaml.SequenceNode:
		return walkList(node, place, replace)
	case yaml.DocumentNode, yaml.ScalarNode, yaml.AliasNode, yaml.StreamNode:
	}

	return nil
}

func walkList(list *yaml.Node, place listPlace, replace func(listPlace)) error {
	if len(list.Content) > 0 && isReplaceMarker(list.Content[0]) && len(list.Content[0].Content) == 2 {
		// The path of a repeated list is known only for the place where it is written out.
		if place.shared || list.Content[0].Anchor != "" {
			return fmt.Errorf("{$patch: replace} at line %d is in a YAML anchor or merge key: write the list out in every place that needs it", list.Content[0].Line)
		}

		if !place.replaced {
			replace(place)
		}

		place.replaced = true
		list.Content = list.Content[1:]
	}

	for i, item := range list.Content {
		if isReplaceMarker(item) {
			return fmt.Errorf("put {$patch: replace} alone at the start of the list at line %d", list.Line)
		}

		if err := walkLists(item, place.enter("["+strconv.Itoa(i)+"]", item), replace); err != nil {
			return err
		}
	}

	return nil
}

// rejectLeftMarkers finds the markers that neither delete nor replace anything. The merge would add
// them to the configuration, for example as a label or an argument named $patch.
//
// An alias can be the last use of a node, if a marker has deleted the place with its anchor. A node can
// contain an alias of itself, so checked has the nodes that need no second look.
func rejectLeftMarkers(node *yaml.Node, checked map[*yaml.Node]struct{}) error {
	if node.Kind == yaml.AliasNode {
		node = node.Alias
	}

	if _, ok := checked[node]; ok {
		return nil
	}

	checked[node] = struct{}{}

	for i, child := range node.Content {
		if node.Kind == yaml.MappingNode && i%2 == 0 && child.Value == "$patch" {
			return fmt.Errorf("$patch: %s at line %d has no effect: use {$patch: replace} as the first item of a list, or $patch: delete in the item to delete",
				node.Content[i+1].Value, child.Line)
		}

		if err := rejectLeftMarkers(child, checked); err != nil {
			return err
		}
	}

	return nil
}

func isReplaceMarker(item *yaml.Node) bool {
	return item.Kind == yaml.MappingNode && findValue(item, "$patch", false) == "replace"
}

func (s *selector) clearNestedList(base reflect.Value, remaining []string) error {
	item := s.parents[len(s.parents)-len(remaining)-1]

	// These lists merge an item into the existing one with the same key, and their items have lists of their own.
	switch list := base.Interface().(type) {
	case v1alpha1.AdmissionPluginConfigList:
		name := findValue(item, "name", false)
		for _, current := range list {
			if current.PluginName == name {
				return s.deleteForPath(reflect.ValueOf(current), remaining)
			}
		}
	case v1alpha1.NetworkDeviceList:
		return s.clearDeviceList(list, item, remaining)
	case v1alpha1.VlanList:
		var vlan v1alpha1.Vlan
		if err := item.Decode(&vlan); err != nil {
			return fmt.Errorf("reading VLAN at line %d: %w", item.Line, err)
		}

		for _, current := range list {
			if current.VlanID == vlan.VlanID {
				return s.deleteForPath(reflect.ValueOf(current), remaining)
			}
		}
	default:
		outer := strings.Join(s.path[:len(s.path)-len(remaining)-1], ".")

		return fmt.Errorf("a list inside an item of %q cannot be replaced: put {$patch: replace} at the start of %q", outer, outer)
	}

	return nil
}

// operation names what the selector does, for error messages.
func (s *selector) operation() string {
	if s.parents != nil {
		return "patch replace"
	}

	return "patch delete"
}

func (s *selector) clearDeviceList(devices v1alpha1.NetworkDeviceList, item *yaml.Node, remaining []string) error {
	var device v1alpha1.Device
	if err := item.Decode(&device); err != nil {
		return fmt.Errorf("reading interface at line %d: %w", item.Line, err)
	}

	for _, current := range devices {
		if matchesDevice(current, &device) {
			return s.deleteForPath(reflect.ValueOf(current), remaining)
		}
	}

	return nil
}

func matchesDevice(current, patch *v1alpha1.Device) bool {
	if patch.DeviceInterface != "" {
		return current.DeviceInterface == patch.DeviceInterface
	}

	return patch.DeviceSelector != nil && current.DeviceSelector != nil && patch.DeviceSelector.Equal(current.DeviceSelector)
}
