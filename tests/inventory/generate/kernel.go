// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package main

import (
	"fmt"
	"strings"
)

// constantsDir holds the constants of the system, including kernel parameter names.
const constantsDir = "pkg/machinery/constants"

// collectKernelArgs lists the kernel command line parameters the system reads, as
// enumerated by the KernelParam* constants.
func collectKernelArgs(ix *sourceIndex) ([]Item, error) {
	var items []Item

	seen := map[string]bool{}

	for _, c := range ix.dir(constantsDir).consts {
		if !strings.HasPrefix(c.name, "KernelParam") || seen[c.value] {
			continue
		}

		seen[c.value] = true

		items = append(items, Item{
			ID:         "kernel." + c.value,
			Name:       c.value,
			GoType:     "constants." + c.name,
			Source:     ix.location(c.pos),
			Doc:        summary(c.doc),
			Deprecated: isDeprecated(c.doc) || strings.Contains(strings.ToLower(c.doc), "not supported anymore"),
		})
	}

	if len(items) == 0 {
		return nil, fmt.Errorf("no KernelParam constants found in %s", constantsDir)
	}

	return items, nil
}
