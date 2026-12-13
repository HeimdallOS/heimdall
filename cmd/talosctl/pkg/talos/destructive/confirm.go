// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

// Package destructive asks the operator to confirm talosctl commands which
// destroy data, such as reset and wipe.
//
// A command builds a [Prompt]: a summary of what is about to be destroyed and
// the text the operator has to type to go ahead. [Ask] prints the summary and
// then either stops (dry run), goes ahead without asking (--yes), refuses
// (standard input is not a terminal, or the action is unsafe and its override
// flag is not set), or asks the operator to type the expected text.
package destructive

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/pflag"
	"golang.org/x/term"

	"github.com/siderolabs/talos/cmd/talosctl/pkg/talos/safeout"
)

// Flags are the confirmation flags shared by destructive commands.
type Flags struct {
	// Yes skips the interactive confirmation.
	Yes bool
	// DryRun prints the summary and exits without changing anything.
	DryRun bool
}

// AddFlags registers --yes and --dry-run on the flag set.
//
// The action is what the command does, such as "reset the nodes", and the
// gerund is its -ing form, such as "resetting".
func (f *Flags) AddFlags(flags *pflag.FlagSet, action, gerund string) {
	flags.BoolVarP(&f.Yes, "yes", "y", false,
		fmt.Sprintf("%s without asking for confirmation; required when standard input is not a terminal", action))
	flags.BoolVar(&f.DryRun, "dry-run", false,
		fmt.Sprintf("print the summary and exit without %s anything", gerund))
}

// Terminal is where the summary is printed and the answer is read from.
type Terminal struct {
	In  io.Reader
	Out io.Writer
	// Interactive is true when In is a terminal the operator types into.
	Interactive bool
}

// StdTerminal returns the terminal of the running process: the answer is read
// from standard input and the summary goes to the filtered standard output.
func StdTerminal() Terminal {
	return Terminal{
		In:          os.Stdin,
		Out:         safeout.Stdout(),
		Interactive: term.IsTerminal(int(os.Stdin.Fd())),
	}
}

// Prompt describes one confirmation.
type Prompt struct {
	// Summary is the text printed before anything else, ending with a newline.
	Summary string
	// Expected is the exact text the operator has to type.
	Expected string
	// Request names what to type, for example "the node name (cp-1)".
	Request string
	// Refusal is set when the action is unsafe; the command refuses it unless Override is true.
	Refusal error
	// OverrideFlag is the flag which overrides Refusal, for example "--force-quorum-loss".
	OverrideFlag string
	// Override is the value of OverrideFlag.
	Override bool
}

// ErrNotConfirmed is returned when the operator typed something other than the expected text.
var ErrNotConfirmed = errors.New("not confirmed")

// Ask prints the summary and decides whether the command may go ahead.
//
// It returns true when the command should run the destructive action, false
// with a nil error for a dry run, and an error when the action is refused or not
// confirmed.
func Ask(term Terminal, flags Flags, p Prompt) (bool, error) {
	if _, err := io.WriteString(term.Out, p.Summary); err != nil {
		return false, fmt.Errorf("printing the summary: %w", err)
	}

	refused := p.Refusal != nil && !p.Override

	if flags.DryRun {
		if refused {
			fmt.Fprintf(term.Out, "\nWithout %s, talosctl refuses to do this: %v\n", p.OverrideFlag, p.Refusal) //nolint:errcheck
		}

		fmt.Fprintln(term.Out, "\nDry run: nothing was changed.") //nolint:errcheck

		return false, nil
	}

	if refused {
		msg := fmt.Sprintf("%v; nothing was changed. Pass %s to go ahead anyway", p.Refusal, p.OverrideFlag)

		if !flags.Yes && !term.Interactive {
			msg += ", together with --yes because standard input is not a terminal"
		}

		return false, errors.New(msg)
	}

	if flags.Yes {
		return true, nil
	}

	if !term.Interactive {
		return false, errors.New("standard input is not a terminal, so talosctl cannot ask for confirmation; nothing was changed. " +
			"Pass --yes to confirm in a script, or --dry-run to only print the summary")
	}

	fmt.Fprintf(term.Out, "\nType %s to confirm: ", p.Request) //nolint:errcheck

	answer, err := bufio.NewReader(term.In).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return false, fmt.Errorf("reading the confirmation: %w", err)
	}

	answer = strings.TrimSpace(answer)

	if answer != p.Expected {
		if answer == "" {
			return false, fmt.Errorf("%w: nothing was typed, so nothing was changed", ErrNotConfirmed)
		}

		return false, fmt.Errorf("%w: expected %q, got %q, so nothing was changed", ErrNotConfirmed, p.Expected, answer)
	}

	return true, nil
}

func plural(n int, singular, pluralForm string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, singular)
	}

	return fmt.Sprintf("%d %s", n, pluralForm)
}
