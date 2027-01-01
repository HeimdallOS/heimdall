// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package v1alpha1

import "reflect"

// Equal reports whether both selectors have the same values.
//
// The operator == compares the address of a pointer field, so two selectors with "physical: true" would differ.
func (s *NetworkDeviceSelector) Equal(other *NetworkDeviceSelector) bool {
	return reflect.DeepEqual(s, other)
}
