// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package destructive_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siderolabs/talos/cmd/talosctl/pkg/talos/destructive"
)

func testPrompt() destructive.Prompt {
	return destructive.Prompt{
		Summary:      "You are about to RESET (wipe) 1 node:\n",
		Expected:     "cp-1",
		Request:      "the node name (cp-1)",
		OverrideFlag: destructive.ForceQuorumLossFlag,
	}
}

func TestAsk(t *testing.T) {
	t.Parallel()

	refused := testPrompt()
	refused.Refusal = errors.New("refusing to reset: etcd would keep 1 of 3 members")

	overridden := refused
	overridden.Override = true

	for _, tt := range []struct {
		name        string
		prompt      destructive.Prompt
		flags       destructive.Flags
		interactive bool
		input       string

		proceed bool
		err     string
		out     []string
	}{
		{
			name:        "typed the node name",
			prompt:      testPrompt(),
			interactive: true,
			input:       "cp-1\n",
			proceed:     true,
			out:         []string{"You are about to RESET", "Type the node name (cp-1) to confirm: "},
		},
		{
			name:        "typed something else",
			prompt:      testPrompt(),
			interactive: true,
			input:       "y\n",
			err:         `not confirmed: expected "cp-1", got "y", so nothing was changed`,
		},
		{
			name:        "typed nothing",
			prompt:      testPrompt(),
			interactive: true,
			input:       "",
			err:         "not confirmed: nothing was typed",
		},
		{
			name:   "not a terminal without --yes",
			prompt: testPrompt(),
			err:    "standard input is not a terminal, so talosctl cannot ask for confirmation; nothing was changed. Pass --yes",
			out:    []string{"You are about to RESET"},
		},
		{
			name:    "not a terminal with --yes",
			prompt:  testPrompt(),
			flags:   destructive.Flags{Yes: true},
			proceed: true,
		},
		{
			name:   "dry run",
			prompt: testPrompt(),
			flags:  destructive.Flags{DryRun: true, Yes: true},
			out:    []string{"You are about to RESET", "Dry run: nothing was changed."},
		},
		{
			name:   "dry run of a refused reset",
			prompt: refused,
			flags:  destructive.Flags{DryRun: true},
			out:    []string{"Without --force-quorum-loss, talosctl refuses to do this: refusing to reset: etcd would keep 1 of 3 members"},
		},
		{
			name:        "refused even with --yes",
			prompt:      refused,
			flags:       destructive.Flags{Yes: true},
			interactive: true,
			err:         "refusing to reset: etcd would keep 1 of 3 members; nothing was changed. Pass --force-quorum-loss to go ahead anyway",
		},
		{
			name:   "refused in a script names both flags",
			prompt: refused,
			err:    "Pass --force-quorum-loss to go ahead anyway, together with --yes because standard input is not a terminal",
		},
		{
			name:        "override still asks",
			prompt:      overridden,
			interactive: true,
			input:       "cp-1\n",
			proceed:     true,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var out strings.Builder

			proceed, err := destructive.Ask(destructive.Terminal{
				In:          strings.NewReader(tt.input),
				Out:         &out,
				Interactive: tt.interactive,
			}, tt.flags, tt.prompt)

			if tt.err != "" {
				require.ErrorContains(t, err, tt.err)
			} else {
				require.NoError(t, err)
			}

			assert.Equal(t, tt.proceed, proceed)

			for _, s := range tt.out {
				assert.Contains(t, out.String(), s)
			}
		})
	}
}

func TestAskNotConfirmedIsDetectable(t *testing.T) {
	t.Parallel()

	_, err := destructive.Ask(destructive.Terminal{
		In:          strings.NewReader("cp-2\n"),
		Out:         &strings.Builder{},
		Interactive: true,
	}, destructive.Flags{}, testPrompt())

	require.ErrorIs(t, err, destructive.ErrNotConfirmed)
}
