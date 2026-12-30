// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package decoder

import (
	"fmt"
	"reflect"
	"slices"
	"strconv"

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
	err := walkLists(root, nil, nil, func(path []string, parents listParents) {
		docs = append(docs, newSelector(path, root, idx, "", "", slices.Clone(parents)))
	})

	return docs, err
}

func walkLists(node *yaml.Node, path []string, parents listParents, replace func([]string, listParents)) error {
	switch node.Kind {
	case yaml.MappingNode:
		for i := 0; i < len(node.Content); i += 2 {
			key := node.Content[i].Value
			if err := walkLists(node.Content[i+1], append(path, key), append(parents, nil), replace); err != nil {
				return err
			}
		}
	case yaml.SequenceNode:
		if len(node.Content) > 0 && isReplaceMarker(node.Content[0]) && len(node.Content[0].Content) == 2 {
			replace(path, parents)
			node.Content = node.Content[1:]
		}

		for i, item := range node.Content {
			if isReplaceMarker(item) {
				return fmt.Errorf("put {$patch: replace} alone at the start of the list at line %d", node.Line)
			}

			if err := walkLists(item, append(path, "["+strconv.Itoa(i)+"]"), append(parents, item), replace); err != nil {
				return err
			}
		}
	}

	return nil
}

func isReplaceMarker(item *yaml.Node) bool {
	return item.Kind == yaml.MappingNode && findValue(item, "$patch", false) == "replace"
}

func (s *selector) clearNestedList(base reflect.Value, remaining []string) error {
	item := s.parents[len(s.parents)-len(remaining)-1]

	// Ordinary slices append their items, so a nested list in one of those
	// items has no existing value to clear. Only keyed lists reuse existing items.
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
	}

	return nil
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

	return patch.DeviceSelector != nil && current.DeviceSelector != nil && *patch.DeviceSelector == *current.DeviceSelector
}
