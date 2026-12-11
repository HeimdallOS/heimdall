// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package main

import "testing"

func TestSummary(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		doc  string
		want string
	}{
		{
			name: "config field",
			doc:  "  description: |\n    Bring the link up or down.\n    Second line.\n\n    Next paragraph.\n  examples:\n    - value: true\n",
			want: "Bring the link up or down. Second line.",
		},
		{
			name: "plain comment",
			doc:  "LinkStatus resource holds physical network link status.\n\nMore details.\n",
			want: "LinkStatus resource holds physical network link status.",
		},
		{
			name: "directives only",
			doc:  "docgen:nodoc\n\nDeprecated: use something else.\n",
			want: "Deprecated: use something else.",
		},
		{
			name: "type with examples",
			doc:  "LinkConfigV1Alpha1 is a config document.\n\n\texamples:\n\t  - value: example()\n\talias: LinkConfig\n",
			want: "LinkConfigV1Alpha1 is a config document.",
		},
	} {
		if got := summary(tc.doc); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}
