// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.
package nodeapi

import (
	"reflect"
	"testing"
	"unicode"

	"github.com/stretchr/testify/assert"
)

// TestMachinedInterfaceMethods verifies that the Machine interface only contains
// the methods nodeapi actually needs, and that every new method is explicitly
// listed here with its minimum role comment. Adding a method without updating
// this test is a compile-time reminder to assign the minimum machined role.
//
// This is the test described in HeimdallOS/heimdall#284.
func TestMachinedInterfaceMethods(t *testing.T) {
	t.Parallel()

	// Enumerate all exported methods of the Machine interface.
	machineType := reflect.TypeOf((*Machine)(nil)).Elem()
	actual := make([]string, 0, machineType.NumMethod())
	for i := range machineType.NumMethod() {
		name := machineType.Method(i).Name
		if len(name) > 0 && unicode.IsUpper(rune(name[0])) {
			actual = append(actual, name)
		}
	}

	// expectedMethods is every exported method that nodeapi currently calls on machined.
	// When you add a new method, update this list and add a comment naming the minimum
	// machined role it requires (so reviewers can verify roleCtx is used correctly).
	expectedMethods := []string{
		"EtcdMemberStatus", // reader — direct etcd call
		"EtcdMembers",      // reader — /machine.MachineService/EtcdMemberList
		"Reboot",           // operator — /machine.MachineService/Reboot
		"Reset",            // admin — /machine.MachineService/Reset
		"Resources",        // reader — /cosi.resource.State/Get (COSI state)
		"ServiceLog",       // reader — /machine.MachineService/Logs
		"Services",         // reader — /machine.MachineService/ServiceList
		"Upgrade",          // admin — /machine.LifecycleService/Upgrade
	}

	assert.ElementsMatch(t, expectedMethods, actual,
		"Machine interface methods changed. Update expectedMethods and set the correct roleCtx in machined.go/machined_upgrade.go")
}
