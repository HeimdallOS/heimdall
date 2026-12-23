// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package main

import (
	"fmt"
	"strings"
)

// collectNodeAPI lists handwritten resources; COSI types remain in resource.
func collectNodeAPI(ix *sourceIndex) ([]Item, error) {
	const directory = "internal/app/nodeapi"

	var items []Item

	for _, declaration := range ix.dir(directory).consts {
		if !strings.HasPrefix(declaration.name, "resource") || declaration.value == "" {
			continue
		}

		items = append(items, Item{
			ID:         "nodeapi." + declaration.value,
			Name:       declaration.value,
			APIVersion: "node.heimdallos.dev/v1alpha1",
			Source:     ix.location(declaration.pos),
		})
	}

	if len(items) == 0 {
		return nil, fmt.Errorf("no handwritten node API resource constants found in %s", directory)
	}

	return items, nil
}
