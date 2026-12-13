// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package destructive

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestMemberAddr(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name string
		urls []string
		want string
	}{
		{"IPv4", []string{"https://172.20.0.2:2379"}, "172.20.0.2"},
		{"IPv6", []string{"https://[fd00::2]:2379"}, "fd00::2"},
		{"first usable URL", []string{"::bad", "https://10.0.0.5:2379"}, "10.0.0.5"},
		{"none", nil, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tt.want, memberAddr(tt.urls))
		})
	}
}
