// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

// Package configpatcher provides methods to patch Talos config.
package configpatcher

// Patch is a jsonpatch.Patch, a TargetedJSONPatch or a StrategicMergePatch.
type Patch any
